// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { QueryClient, QueryKey } from "@tanstack/react-query";

import {
  analyzeMessageProfileChange,
  getGetMessageProfileQueryKey,
  getListMessageProfilesQueryKey,
  getMessageProfile,
  listMessageProfiles,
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
import type {
  ImpactRouteState,
  MessageProfile,
  Organization,
  ProfileChange,
  ProfileImpact,
  Route,
} from "../api/gen/model";
import { isApiError } from "./api";
import { allPages } from "./message-profiles";

// A 409 can make only part of a proposal obsolete. A subsequent 422
// contains no graph. Ask for the current dependencies without the optional
// choices, retain those still applicable, then analyze that exact request.
export async function reviewChange(change: ProfileChange, signal: AbortSignal) {
  const subject = change.action === "transfer_profile" || change.action === "delete_profile";
  try {
    return { change, impact: await analyzeMessageProfileChange(change, { signal }) };
  } catch (error) {
    if (
      !isApiError(error) ||
      error.status !== 422 ||
      !(
        change.replacements?.length ||
        change.reset_route_ids?.length ||
        (subject && change.default_profile_id)
      )
    )
      throw error;
  }
  const primary = { ...change };
  delete primary.replacements;
  delete primary.reset_route_ids;
  if (subject) delete primary.default_profile_id;
  const [current, catalogue] = await Promise.all([
    analyzeMessageProfileChange(primary, { signal }),
    allPages((cursor) => listMessageProfiles({ limit: 500, cursor }, { signal })),
  ]);
  const available = (id: string, owner: string | null) =>
    catalogue.items.some(
      (item) =>
        item.id === id &&
        (!subject || id !== change.profile_id) &&
        (item.owning_team_id === null || item.owning_team_id === owner),
    );
  const next = { ...primary };
  if (
    current.default_required &&
    change.default_profile_id &&
    available(change.default_profile_id, null)
  )
    next.default_profile_id = change.default_profile_id;
  const byId = new Map(current.routes.map((row) => [row.id, row]));
  const replacements = change.replacements?.filter((choice) => {
    const row = byId.get(choice.route_id);
    if (row?.effect !== "needs_replacement") return false;
    const owner =
      change.action === "change_route_owner"
        ? (change.owning_team_id ?? null)
        : row.before.owning_team_id;
    return choice.profile_id === null || available(choice.profile_id, owner);
  });
  if (replacements?.length) next.replacements = replacements;
  const reset = change.reset_route_ids?.filter((id) => {
    const row = byId.get(id);
    return (
      row?.effect === "pin" ||
      (row?.effect === "needs_replacement" && row.before.profile_id === null)
    );
  });
  if (reset?.length) next.reset_route_ids = reset;
  return { change: next, impact: await analyzeMessageProfileChange(next, { signal }) };
}

export interface AppliedChange {
  route?: Route;
  expectedRoute?: ImpactRouteState;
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
    else if (action === "assign_route" || action === "change_route_owner") {
      fresh.route = await getRoute(id);
      fresh.expectedRoute = result.routes.find((row) => row.id === id)?.after;
    } else if (action !== "delete_profile") fresh.profile = await getMessageProfile(id);
    const current = fresh.organization ?? fresh.route ?? fresh.profile;
    if (current && current.id === id) {
      // A direct link can use an alias. Only mirror the canonical result to
      // a key whose last read actually resolved to this same resource.
      const readers = new Set([target]);
      if (activeKey && client.getQueryData<{ id: string }>(activeKey)?.id === id)
        readers.add(activeKey);
      for (const queryKey of readers) {
        await client.cancelQueries({ queryKey });
        if (queryKey !== target && client.getQueryData<{ id: string }>(queryKey)?.id !== id)
          continue;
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

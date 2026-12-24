// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect } from "@playwright/test";

import type {
  AuditEntry,
  MessageProfile,
  MessageProfileList,
  Organization,
  ProfileChange,
  ProfileImpact,
  Route,
  RouteMessageProfile,
  RoutePolicy,
} from "../src/api/gen/model";
import { profiles, routes } from "./message-block-fixtures";
import { type Api, ensureTeam, removeRoute, removeTeamsBySlug } from "./support";

export const changes = "/api/v1/message-profile-changes";
export const settings = "/api/v1/organization";
export const teamX = "impact-finance";
const teamY = "impact-support";
const prefix = "Impact · ";

export async function apply(admin: Api, change: ProfileChange) {
  const impact = await admin.call<ProfileImpact>("POST", changes + "/preview", change);
  expect(impact.complete).toBe(true);
  return admin.call<ProfileImpact>(
    "POST",
    changes,
    { change, confirmation: impact.confirmation },
    { "If-Match": impact.etag },
  );
}

export async function assignments(admin: Api) {
  const list = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
  const original = list.default_message_profile_id;
  const preset = list.items.find((item) => item.system_key === "detailed");
  if (!preset) throw new Error("Missing Detailed");
  const plans = await admin.call<{ items: { id: string; policy: RoutePolicy }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  const plan = plans.items.find((item) => item.id === "paging");
  if (!plan) throw new Error("Missing Paging");
  const x = await ensureTeam(admin, teamX);
  const y = await ensureTeam(admin, teamY);
  const shared = await admin.call<MessageProfile>("POST", profiles, {
    name: prefix + "Shared",
    source_id: preset.id,
    source_etag: preset.etag,
  });
  const labels = shared.document.blocks.find((block) => block.kind === "labels");
  const alerts = shared.document.blocks.find((block) => block.kind === "alerts");
  if (!labels || !alerts) throw new Error("Missing Labels or Alerts");
  const order = { order: [alerts.id, labels.id] };
  const thread = { telegram: { thread: { links_enabled: false } } };
  const names = new Set<string>();
  const add = async (name: string, owner: string | null, selection: RouteMessageProfile) => {
    const full = prefix + name;
    names.add(full);
    return admin.call<Route>("POST", routes, {
      name: full,
      matchers: [{ label: "category", op: "=", value: "assignment-" + name }],
      group_key: ["alertname"],
      policy: plan.policy,
      owning_team_id: owner,
      message_profile: selection,
    });
  };
  const read = (r: Route) => admin.call<Route>("GET", routes + "/" + r.id);
  const profile = () => admin.call<MessageProfile>("GET", profiles + "/" + shared.id);
  const organization = () => admin.call<Organization>("GET", settings);
  const audit = async (type: string, id: string) => {
    const response = await admin.call<{ items: AuditEntry[] }>(
      "GET",
      "/api/v1/audit-log?resource_type=" +
        type +
        "&resource_id=" +
        id +
        "&action=" +
        type +
        ".updated&limit=500",
    );
    return response.items.map((entry) => entry.id);
  };
  const snapshot = async (affected: Route[]) => {
    const org = await organization();
    return {
      org,
      profile: await profile(),
      routes: await Promise.all(affected.map(read)),
      profileAudit: await audit("message_profile", shared.id),
      orgAudit: await audit("organization", org.id),
      routesAudit: await Promise.all(affected.map((r) => audit("route", r.id))),
    };
  };
  const setDefault = async (id: string) => {
    const change = { action: "change_default", default_profile_id: id } as const;
    const check = await admin.call<ProfileImpact>("POST", changes + "/preview", change);
    // The disposable Organization must not pin another spec's custom inheritor.
    expect(check.routes.filter((row) => row.effect === "pin")).toEqual([]);
    await apply(admin, change);
  };
  const cleanup = async () => {
    for (const name of names) await removeRoute(admin, name);
    if ((await organization()).default_message_profile_id === shared.id) await setDefault(original);
    const current = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
    if (current.items.some((item) => item.id === shared.id))
      await apply(admin, { action: "delete_profile", profile_id: shared.id });
    await removeTeamsBySlug(admin, [teamX, teamY]);
  };
  return {
    x,
    y,
    shared,
    original,
    labels,
    order,
    thread,
    add,
    read,
    profile,
    organization,
    setDefault,
    snapshot,
    cleanup,
  };
}

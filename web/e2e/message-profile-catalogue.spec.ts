// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Real users and saved configuration in the Playwright run's disposable Organization.
// Only the readiness and unavailable-operation cases emulate a different server revision.

import { expect, type Page, type Response } from "@playwright/test";

import type {
  MessageProfile,
  MessageProfileList,
  Organization,
  ProfileImpact,
  Route,
  RouteList,
} from "../src/api/gen/model";
import { test } from "./admin-language";
import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  chooseLanguage,
  createRoute,
  ensureLocalUser,
  ensureTeam,
  expectNoHorizontalScroll,
  removeRoute,
  removeTeamsBySlug,
  shot,
  signIn,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

const catalogue = "/message-profiles";
const settings = "/admin/organization/alert-handling";
const profiles = "/api/v1/message-profiles";
const organization = "/api/v1/organization";
const routes = "/api/v1/routes";
const changes = "/api/v1/message-profile-changes";
const team = "mp-catalogue";
const explicit = "Management-MP";
const customized = "Local-MP";
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const profileRow = (page: Page, name: string) =>
  page.getByTestId("message-profile").filter({ has: button(page, name) });

let admin: Api;
let original: Organization;
let compact: MessageProfile;
let detailed: MessageProfile;
let teamProfile: MessageProfile;
let fixed: Route;
const created = new Set<string>();

async function organizationUpdate(patch: Partial<Organization>) {
  const current = await admin.call<Organization>("GET", organization);
  const {
    id: _id,
    etag,
    critical_is_urgent: _urgent,
    managed_by: _managed,
    outgoing_heartbeat: heartbeat,
    ...rest
  } = current;
  const { password_status: _password, ...proxy } = heartbeat.proxy;
  await admin.call(
    "PUT",
    organization,
    { ...rest, outgoing_heartbeat: { proxy }, ...patch },
    { "If-Match": etag },
  );
}

async function removeProfile(id: string) {
  const change = { action: "delete_profile", profile_id: id };
  const impact = await admin.call<ProfileImpact>("POST", changes + "/preview", change);
  expect(impact.complete).toBe(true);
  await admin.call(
    "POST",
    changes,
    { change, confirmation: impact.confirmation },
    { "If-Match": impact.etag },
  );
}

async function newRoute(name: string, fields: Partial<Route>): Promise<Route> {
  const id = await createRoute(name, name, ["alertname"]);
  const path = routes + "/" + id;
  const { matchers, group_key, policy, etag } = await admin.call<Route>("GET", path);
  return admin.call<Route>(
    "PUT",
    path,
    { name, matchers, group_key, policy, ...fields },
    { "If-Match": etag },
  );
}

test.beforeAll(async () => {
  admin = await adminApi();
  original = await admin.call<Organization>("GET", organization);
  const list = await admin.call<MessageProfileList>("GET", profiles);
  const builtin = (key: string) =>
    admin.call<MessageProfile>(
      "GET",
      profiles + "/" + list.items.find((p) => p.system_key === key)?.id,
    );
  compact = await builtin("compact");
  detailed = await builtin("detailed");
  expect(original.default_message_profile_id).toBe(compact.id);
  const teamID = await ensureTeam(admin, team);
  teamProfile = await admin.call<MessageProfile>("POST", profiles, {
    name: "Team alerts",
    source_id: compact.id,
    source_etag: compact.etag,
    owning_team_id: teamID,
    managed_by: "terraform",
  });
  created.add(teamProfile.id);
  fixed = await newRoute(explicit, { message_profile: { profile_id: compact.id } });
});

test.afterAll(async () => {
  try {
    await removeRoute(admin, customized);
    await removeRoute(admin, explicit);
    await organizationUpdate({
      instance_labels: original.instance_labels,
      default_message_profile_id: original.default_message_profile_id,
      message_status_styles: original.message_status_styles,
      message_label_exclusions: original.message_label_exclusions,
    });
    for (const id of created) await removeProfile(id);
    await removeTeamsBySlug(admin, [team]);
  } finally {
    await admin.dispose();
  }
});

async function openProfile(page: Page, name: string) {
  const trigger = button(page, name);
  await trigger.focus();
  await page.keyboard.press("Enter");
  await expect(trigger).toHaveAttribute("aria-expanded", "true");
  await expect(trigger).toBeFocused();
}

for (const language of ["en", "ru"] as const) {
  const ru = language === "ru";
  const title = ru ? "Профили сообщений" : "Message profiles";
  const org = ru ? "Организация" : "Organization";
  const save = ru ? "Сохранить" : "Save";
  const copy = ru ? "Копировать" : "Copy";
  const rename = ru ? "Переименовать" : "Rename";
  const select = ru ? "Профиль сообщений по умолчанию" : "Default Message profile";
  for (const role of ["viewer", "responder", "admin"] as const) {
    test(`${role} inspects Detailed at 1280 and 360 px in ${language}`, async ({
      page,
      signInAdmin,
    }) => {
      const csp = watchCsp(page);
      if (role === "admin") {
        await signInAdmin(admin, language);
      } else {
        const login = `mp-${role}-${language}`;
        await ensureLocalUser(admin, login, role);
        await signIn(page, login, TEAM_SPEC_PASSWORD);
        if (ru) {
          await page.goto("/profile");
          await chooseLanguage(page, "ru");
        }
      }
      if (ru) await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      await page
        .getByRole("navigation", { name: ru ? "Основная" : "Main" })
        .getByRole("link", { name: org, exact: true })
        .click();
      const link = page
        .getByRole("navigation", { name: org })
        .getByRole("link", { name: title, exact: true });
      await expect(link).toHaveAttribute("href", catalogue);
      await link.click();
      await expect(page.getByRole("heading", { name: title, level: 1 })).toBeVisible();
      const writes: string[] = [];
      page.on("request", (req) => {
        if (req.method() !== "GET" && req.url().includes("/api/v1/message-profile"))
          writes.push(req.url());
      });
      for (const width of [1280, 360]) {
        await page.setViewportSize({ width, height: 800 });
        await page.goto(catalogue);
        await expect(profileRow(page, "Compact")).toContainText(
          ru ? "По умолчанию для организации" : "Organization default",
        );
        await expect(profileRow(page, teamProfile.name)).toContainText(team);
        await expect(profileRow(page, teamProfile.name)).toContainText("terraform");
        await expectNoHorizontalScroll(page);
        const prefix = `mp-${language}-${role}-${width}`;
        await shot(page, prefix + "-catalogue");
        await openProfile(page, "Detailed");
        await expect(
          page.getByText(ru ? "Метки группировки" : "Group Labels", { exact: true }),
        ).toBeVisible();
        await expect(
          page.getByText(ru ? "Общие метки" : "Common Labels", { exact: true }),
        ).toBeVisible();
        await expect(button(page, copy)).toHaveCount(role === "admin" ? 1 : 0);
        await expect(button(page, ru ? "Создать профиль" : "Create profile")).toHaveCount(
          role === "admin" ? 1 : 0,
        );
        for (const name of [
          rename,
          save,
          ru ? "Удалить" : "Delete",
          ru ? "Передать профиль" : "Transfer profile",
          ru ? "Удалить профиль" : "Delete profile",
        ])
          await expect(button(page, name)).toHaveCount(0);
        await expectNoHorizontalScroll(page);
        await shot(page, prefix + "-inspection");
        await openProfile(page, "Compact");
        await expect(profileRow(page, "Compact")).toContainText(explicit);
        await expect(profileRow(page, "Compact")).toContainText(/Default/);
        await expect(profileRow(page, "Compact")).toContainText(
          ru ? "Блоки сообщения" : "Message blocks",
        );
        await expect(button(page, rename)).toHaveCount(0);
        await expect(button(page, save)).toHaveCount(0);
        await openProfile(page, teamProfile.name);
        await expect(button(page, ru ? "Передать профиль" : "Transfer profile")).toHaveCount(
          role === "admin" ? 1 : 0,
        );
        await expect(button(page, ru ? "Удалить профиль" : "Delete profile")).toHaveCount(
          role === "admin" ? 1 : 0,
        );
        await expect(profileRow(page, teamProfile.name)).toContainText(
          ru ? "Блоки сообщения" : "Message blocks",
        );
        if (role === "admin") {
          await button(page, rename).click();
          const dialog = page.getByRole("dialog");
          await expect(dialog.getByRole("note")).toContainText(
            ru
              ? "(профиль сообщений) управляет terraform"
              : "Message profile is managed by terraform",
          );
          await expect(dialog.getByRole("button", { name: save })).toBeEnabled();
          await expectNoHorizontalScroll(page);
          await shot(page, prefix + "-managed");
          await page.keyboard.press("Escape");
          await expect(dialog).toHaveCount(0);
          await expect(button(page, rename)).toBeFocused();
          await page.goto(settings);
          const choice = page.getByRole("combobox", { name: select });
          await expect(choice).toHaveValue(compact.id);
          await expect(choice.locator(`option[value="${teamProfile.id}"]`)).toHaveCount(0);
          await expectNoHorizontalScroll(page);
          await shot(page, prefix + "-defaults");
        } else {
          for (const name of [rename, copy, save, ru ? "Удалить" : "Delete"])
            await expect(button(page, name)).toHaveCount(0);
          await page.goto(settings);
          await expect(
            page.getByRole("heading", { name: ru ? "Нет доступа" : "No access" }),
          ).toBeVisible();
          await expect(button(page, save)).toHaveCount(0);
        }
      }
      expect(writes).toEqual([]);
      expect(csp).toEqual([]);
    });
  }
}

async function saveRequest(
  page: Page,
  method: string,
  path: string,
  status: number,
): Promise<Response> {
  const response = page.waitForResponse(
    (res) => res.request().method() === method && new URL(res.url()).pathname === path,
  );
  await button(page, "Save").click();
  const saved = await response;
  expect(saved.status()).toBe(status);
  return saved;
}

async function createFromDialog(page: Page, name: string) {
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("textbox", { name: "Profile name" }).fill(name);
  const response = await saveRequest(page, "POST", profiles, 201);
  const profile: MessageProfile = await response.json();
  created.add(profile.id);
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText(`Saved ${name}.`, { exact: true })).toBeVisible();
  await expect(button(page, name)).toHaveAttribute("aria-expanded", "true");
  return { profile, request: response.request() };
}

async function renameCopy(
  page: Page,
  profile: MessageProfile,
  name: string,
): Promise<MessageProfile> {
  await button(page, "Rename").click();
  await page.getByRole("textbox", { name: "Profile name" }).fill(name);
  const response = await saveRequest(page, "PUT", profiles + "/" + profile.id, 200);
  expect(await response.request().headerValue("If-Match")).toBe(profile.etag);
  expect(response.request().postDataJSON()).toEqual({ name });
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(button(page, name)).toBeVisible();
  return response.json();
}

test("a blank Heading, independent copy and persisted defaults keep explicit Routes unchanged", async ({
  page,
  signInAdmin,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(admin);
  await page.goto(catalogue);
  await button(page, "Create profile").click();
  const blank = await createFromDialog(page, "Minimal");
  expect(blank.request.postDataJSON()).toEqual({
    name: "Minimal",
    document: {
      blocks: [
        { id: expect.stringMatching(/^MB[0-9A-HJKMNP-TV-Z]{12}$/), kind: "heading", settings: {} },
      ],
    },
  });
  expect(blank.profile.document.blocks).toHaveLength(1);
  await button(page, "Delete profile").click();
  const deletion = page.waitForResponse(
    (res) => res.request().method() === "POST" && new URL(res.url()).pathname === changes,
  );
  await button(page, "Confirm changes").click();
  const deleted = await deletion;
  expect(deleted.status()).toBe(200);
  created.delete(blank.profile.id);
  expect(deleted.request().postDataJSON().change).toEqual({
    action: "delete_profile",
    profile_id: blank.profile.id,
  });
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(profileRow(page, "Minimal")).toHaveCount(0);
  await expect(page.getByText("Saved Minimal.", { exact: true })).toHaveCount(0);
  await openProfile(page, "Detailed");
  await button(page, "Copy").click();
  const copied = await createFromDialog(page, "Operations");
  expect(copied.request.postDataJSON()).toEqual({
    name: "Operations",
    source_id: detailed.id,
    source_etag: detailed.etag,
  });
  const ids = new Set(detailed.document.blocks.map((block) => block.id));
  expect(copied.profile.document.blocks.map((block) => block.kind)).toEqual(
    detailed.document.blocks.map((block) => block.kind),
  );
  expect(copied.profile.document.blocks.every((block) => !ids.has(block.id))).toBe(true);
  const renamed = await renameCopy(page, copied.profile, "Renamed");
  expect(await admin.call("GET", profiles + "/" + detailed.id)).toEqual(detailed);
  const operations = await renameCopy(page, renamed, "Operations");
  await page.goto(settings);
  const select = page.getByLabel("Default Message profile", { exact: true });
  await select.selectOption(operations.id);
  await button(page, "Save").click();
  const dialog = page.getByRole("dialog", { name: "Change the default Message profile" });
  await dialog.getByRole("button", { name: "Confirm changes" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText("Changes applied.", { exact: true })).toBeVisible();
  expect(await admin.call("GET", organization)).toMatchObject({
    default_message_profile_id: operations.id,
  });
  const emoji = page.getByLabel("Emoji for Firing", { exact: true });
  const invalid = "Enter one emoji of up to eight Unicode code points.";
  const puts: string[] = [];
  const confirmations: string[] = [];
  page.on("request", (request) => {
    if (request.method() === "PUT" && request.url().endsWith(organization))
      puts.push(request.method());
    if (request.url().includes(changes)) confirmations.push(request.method());
  });
  await emoji.fill("👩🏿‍❤️‍💋‍👩");
  await button(page, "Save").click();
  await expect(page.getByText(invalid, { exact: true })).toBeVisible();
  await expect(emoji).toBeFocused();
  await expect(emoji).toHaveValue("👩🏿‍❤️‍💋‍👩");
  expect(puts).toEqual([]);
  for (const value of ["🔥🔥", "OK"]) {
    await emoji.fill(value);
    const refused = await saveRequest(page, "PUT", organization, 422);
    expect(await refused.json()).toMatchObject({
      errors: expect.arrayContaining([
        expect.objectContaining({ pointer: "/message_status_styles/firing/emoji" }),
      ]),
    });
    await expect(page.getByText(invalid, { exact: true })).toBeVisible();
    await expect(emoji).toHaveValue(value);
    await expect(select).toHaveValue(operations.id);
    await expect(emoji).toBeFocused();
  }
  const next = {
    firing: { emoji: "👩‍❤️‍💋‍👩", color: "#c81320" },
    acknowledged: { emoji: "🟡", color: "#ef9510" },
    snoozed: { emoji: "💤", color: "#627381" },
    resolved: { emoji: "✅", color: "#088250" },
    storm: { emoji: "⚡", color: "#7951bf" },
  };
  for (const [key, style] of Object.entries(next)) {
    const name = key.charAt(0).toUpperCase() + key.slice(1);
    await page.getByLabel("Emoji for " + name, { exact: true }).fill(style.emoji);
    await page.getByLabel("Colour of " + name, { exact: true }).fill(style.color);
  }
  const exclusions = ["app.kubernetes.io/name", "k8s.*"];
  for (const [index, pattern] of exclusions.entries()) {
    await button(page, "Add exclusion").click();
    const input = page.getByLabel(`Excluded labels, entry ${index + 1}`, { exact: true });
    await expect(input).toBeFocused();
    await input.fill(pattern);
  }
  const expected = {
    default_message_profile_id: operations.id,
    message_status_styles: next,
    message_label_exclusions: exclusions,
  };
  const before = await admin.call<Organization>("GET", organization);
  const saved = await saveRequest(page, "PUT", organization, 200);
  expect(saved.request().postDataJSON()).toMatchObject({
    message_status_styles: next,
    message_label_exclusions: exclusions,
  });
  expect(saved.request().postDataJSON()).not.toHaveProperty("default_message_profile_id");
  expect(await saved.request().headerValue("If-Match")).toBe(before.etag);
  await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
  await page.reload();
  await expect(select).toHaveValue(operations.id);
  for (const [key, style] of Object.entries(next)) {
    const name = key.charAt(0).toUpperCase() + key.slice(1);
    await expect(page.getByLabel("Emoji for " + name, { exact: true })).toHaveValue(style.emoji);
    await expect(page.getByLabel("Colour of " + name, { exact: true })).toHaveValue(style.color);
  }
  await expect(page.getByLabel("Excluded labels, entry 2", { exact: true })).toHaveValue("k8s.*");
  expect(await admin.call("GET", organization)).toMatchObject(expected);
  expect(await admin.call("GET", profiles)).toMatchObject(expected);
  const list = await admin.call<RouteList>("GET", routes);
  expect(list.items.find((route) => route.id === fixed.id)).toMatchObject({
    etag: fixed.etag,
    message_profile: { profile_id: compact.id },
  });
  expect(list.items.find((route) => route.is_default)?.message_profile?.profile_id).toBeNull();
  await shot(page, "mp-saved");
  await page.goto(catalogue);
  await openProfile(page, "Operations");
  await expect(profileRow(page, "Operations")).toContainText(/Inherited by .*Default/);
  await expect(profileRow(page, "Operations")).not.toContainText(explicit);
  await page.goto(settings);
  for (const index of [2, 1]) await button(page, `Remove Excluded labels, entry ${index}`).click();
  const cleared = await saveRequest(page, "PUT", organization, 200);
  expect(cleared.request().postDataJSON()).toMatchObject({ message_label_exclusions: [] });
  expect(cleared.request().postDataJSON()).not.toHaveProperty("message_status_styles");
  expect(cleared.request().postDataJSON()).not.toHaveProperty("default_message_profile_id");
  await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
  expect(await admin.call("GET", organization)).toMatchObject({ message_label_exclusions: [] });

  // One customized inheritor prevents an ordinary PUT. The proposal stays on
  // the page and no other settings or assignments are committed alongside it.
  const common = operations.document.blocks.find(
    (block) => block.kind === "labels" && block.settings.source === "common",
  );
  if (!common) throw new Error("The copy of Detailed lacks Common Labels");
  const selection = {
    profile_id: null,
    route_override: { changes: [{ id: common.id, settings: { labels: ["instance"] } }] },
  };
  const local = await newRoute(customized, { message_profile: selection });
  expect(local.message_profile).toMatchObject(selection);
  const beforeImpact = await admin.call<Organization>("GET", organization);
  await select.selectOption(compact.id);
  await emoji.fill("⏰");
  const attempts = puts.length;
  await button(page, "Save").click();
  await expect(dialog.getByTestId("impact-route").filter({ hasText: customized })).toContainText(
    "Pin the previous default",
  );
  await expectNoHorizontalScroll(page);
  await shot(page, "mp-impact");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(select).toHaveValue(compact.id);
  await expect(emoji).toHaveValue("⏰");
  expect(puts).toHaveLength(attempts);
  expect(confirmations).toEqual(["POST"]);
  expect(await admin.call("GET", organization)).toEqual(beforeImpact);
  expect(await admin.call("GET", routes + "/" + local.id)).toMatchObject({
    etag: local.etag,
    message_profile: selection,
  });
  expect(csp).toEqual([]);
});

test("a concurrent Organization update keeps the unsaved palette and requires reload", async ({
  page,
  signInAdmin,
}) => {
  await signInAdmin(admin);
  await page.goto(settings);
  const storm = page.getByLabel("Emoji for Storm", { exact: true });
  await storm.fill("🌊");
  await page.route("**/api/v1/organization", async (route) => {
    if (route.request().method() === "PUT")
      await organizationUpdate({ message_label_exclusions: ["elsewhere"] });
    await route.continue();
  });
  await saveRequest(page, "PUT", organization, 412);
  await expect(
    page.getByText("Someone else changed these settings. Reload to see them."),
  ).toBeVisible();
  await expect(storm).toHaveValue("🌊");
  await expect(button(page, "Save")).toBeDisabled();
  await button(page, "Reload").click();
  await expect(page.getByLabel("Excluded labels, entry 1", { exact: true })).toHaveValue(
    "elsewhere",
  );
});

for (const state of ["absent", "false", "501"] as const) {
  test(`${state} readiness leaves the previous controls available`, async ({
    page,
    signInAdmin,
  }) => {
    if (state !== "501") {
      await page.route("**/api/v1/me", async (route) => {
        const response = await route.fetch();
        const me: { message_profiles_ready?: boolean } = await response.json();
        if (state === "absent") delete me.message_profiles_ready;
        else me.message_profiles_ready = false;
        await route.fulfill({ response, json: me });
      });
    } else {
      await page.route("**/api/v1/message-profiles?*", (route) =>
        route.fulfill({
          status: 501,
          contentType: "application/problem+json",
          json: { status: 501, title: "Not implemented" },
        }),
      );
    }
    const requests: string[] = [];
    page.on("request", (request) => {
      const path = new URL(request.url()).pathname;
      if (path.startsWith("/api/v1/message-profile") || path.endsWith("/tests"))
        requests.push(path);
    });
    await signInAdmin(admin);
    await page.goto(catalogue);
    await expect(page.getByText(/Message profiles are unavailable/)).toBeVisible();
    if (state !== "501")
      await expect(page.getByRole("link", { name: "Message profiles" })).toHaveCount(0);
    await expect(button(page, "Create profile")).toHaveCount(0);
    const connected = page.waitForResponse(
      (res) => res.ok() && new URL(res.url()).pathname === "/api/v1/live-updates",
    );
    await page.goto(settings);
    await connected;
    await expect(page.getByRole("heading", { name: "Alert handling", level: 1 })).toBeVisible();
    if (state === "501")
      await expect(page.getByText(/Message profiles are unavailable/)).toBeVisible();
    await expect(page.getByTestId("profile-defaults")).toHaveCount(0);
    const label = "mp_" + state;
    await button(page, "Add label").click();
    await page
      .getByRole("textbox", { name: /^Instance labels, entry \d+$/ })
      .last()
      .fill(label);
    // The Organization live hint invalidates both settings and the catalogue.
    // Observe the actual reread before checking the unavailable operation.
    const refreshed = page.waitForResponse(
      (res) => res.request().method() === "GET" && new URL(res.url()).pathname === organization,
    );
    const saved = await saveRequest(page, "PUT", organization, 200);
    expect(await (await refreshed).json()).toMatchObject({
      instance_labels: expect.arrayContaining([label]),
    });
    await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
    for (const key of [
      "default_message_profile_id",
      "message_status_styles",
      "message_label_exclusions",
    ]) {
      expect(saved.request().postDataJSON()).not.toHaveProperty(key);
    }
    expect(requests).toEqual(state === "501" ? [profiles, profiles] : []);
    if (state === "501") {
      await page.unroute("**/api/v1/message-profiles?*");
      await button(page, "Reload").click();
      await expect(page.getByTestId("profile-defaults")).toBeVisible();
    }
    await page.goto(`/routes/${fixed.id}/message-layout`);
    await expect(page.getByTestId("layout-apply")).toBeVisible();
    await expect(page.getByTestId("layout-source")).toBeVisible();
    expect(requests).toEqual(state === "501" ? [profiles, profiles, profiles] : []);
  });
}

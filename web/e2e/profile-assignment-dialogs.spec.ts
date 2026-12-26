// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, type Page, type Request } from "@playwright/test";

import type {
  MessageProfile,
  MessageProfileList,
  ProfileImpact,
  Route,
} from "../src/api/gen/model";
import { test } from "./admin-language";
import { profiles, routes } from "./message-block-fixtures";
import { apply, assignments, changes, teamX } from "./profile-assignment-fixtures";
import {
  type Api,
  adminApi,
  expectNoHorizontalScroll,
  shotOf,
  signInAdmin,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });
let admin: Api;
let seed: Awaited<ReturnType<typeof assignments>>;

test.beforeAll(async () => {
  admin = await adminApi();
});
test.beforeEach(async () => {
  seed = await assignments(admin);
});
test.afterEach(async () => {
  await seed.cleanup();
});
test.afterAll(async () => {
  await admin.dispose();
});

const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const dialog = (page: Page) => page.getByRole("dialog");
const confirm = (page: Page) => button(page, "Confirm changes");
const affected = (page: Page, r: Route) =>
  dialog(page).getByTestId("impact-route").filter({ hasText: r.id });
const replacement = (page: Page, r: Route) => affected(page, r).getByRole("combobox");
const openCatalogue = async (page: Page) => {
  await page.goto("/message-profiles");
  await button(page, seed.shared.name).click();
};
const openRoute = async (page: Page, r: Route) => {
  await page.goto("/routes/" + r.id);
  await expect(button(page, "Assign Message profile")).toBeEnabled();
};
const chooseDefault = async (page: Page, id: string) => {
  await page.goto("/admin/organization/alert-handling");
  await page.getByLabel("Default Message profile", { exact: true }).selectOption(id);
  await button(page, "Save").click();
};

async function commit(page: Page, status = 200) {
  const response = page.waitForResponse(
    (res) => res.url().endsWith(changes) && res.request().method() === "POST",
  );
  await confirm(page).click();
  const answer = await response;
  expect(answer.status(), await answer.text()).toBe(status);
  if (status === 200) await expect(dialog(page)).toHaveCount(0);
  return answer;
}

for (const language of ["en", "ru"] as const) {
  const ru = language === "ru";
  test(
    "cancel transfer preserves assignments at 1280 and 360 in " + language,
    async ({ page, signInAdmin: signInWithLanguage }) => {
      const csp = watchCsp(page);
      await signInWithLanguage(admin, language);
      if (ru) {
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      }
      const r = await seed.add("Cancellable", null, {
        profile_id: seed.shared.id,
        route_override: seed.order,
      });
      const before = await seed.snapshot([r]);
      const commits: string[] = [];
      page.on("request", (request) => {
        if (request.url().endsWith(changes)) commits.push(request.method());
      });
      for (const width of [1280, 360]) {
        await page.setViewportSize({ width, height: 800 });
        await openCatalogue(page);
        const start = button(page, ru ? "Передать профиль" : "Transfer profile");
        await start.focus();
        await page.keyboard.press("Enter");
        await dialog(page)
          .getByLabel(ru ? "Новый владелец" : "New owner", { exact: true })
          .selectOption(seed.x);
        await expect(affected(page, r)).toContainText(ru ? "Порядок блоков" : "Block order");
        await expect(affected(page, r)).toContainText(seed.labels.id);
        const finish = button(page, ru ? "Подтвердить изменения" : "Confirm changes");
        await expect(finish).toBeDisabled();
        await replacement(page, r).selectOption("inherit");
        await expect(finish).toBeEnabled();
        await finish.focus();
        await expect(finish).toBeFocused();
        await expectNoHorizontalScroll(page);
        expect(
          await dialog(page).evaluate((element) => element.scrollWidth <= element.clientWidth),
        ).toBe(true);
        await shotOf(dialog(page), "assignment-" + language + "-" + width);
        await page.keyboard.press("Escape");
        await expect(dialog(page)).toHaveCount(0);
        await expect(start).toBeFocused();
      }
      expect(commits).toEqual([]);
      expect(await seed.snapshot([r])).toEqual(before);
      expect(csp).toEqual([]);
    },
  );
}

test("a new Route and a changed assignment invalidate the whole transfer before any write", async ({
  page,
}) => {
  await seed.setDefault(seed.shared.id);
  const keep = await seed.add("Keep", seed.x, {
    profile_id: seed.shared.id,
    route_override: seed.order,
  });
  const order = await seed.add("Order", seed.y, {
    profile_id: seed.shared.id,
    route_override: seed.order,
  });
  const thread = await seed.add("Thread", null, { profile_id: null, route_channels: seed.thread });
  await signInAdmin(page);
  await openCatalogue(page);
  await button(page, "Transfer profile").click();
  await dialog(page).getByLabel("New owner", { exact: true }).selectOption(seed.x);
  await expect(affected(page, keep)).toContainText("Keep the current choice");
  await expect(replacement(page, keep)).toHaveCount(0);
  await expect(affected(page, order)).toContainText("Block order");
  await expect(affected(page, thread)).toContainText("Thread settings");
  await expect(confirm(page)).toBeDisabled();
  const complete = async () => {
    await dialog(page).getByLabel("Replacement Organization default").selectOption(seed.original);
    await replacement(page, order).selectOption("inherit");
    await replacement(page, thread).selectOption(seed.original);
  };
  await complete();
  await expect(confirm(page)).toBeEnabled();
  const late = await seed.add("Late", null, { profile_id: seed.shared.id });
  const { name, matchers, group_key, policy } = order;
  await admin.call(
    "PUT",
    routes + "/" + order.id,
    { name, matchers, group_key, policy, owning_team_id: seed.y, description: "Other session" },
    { "If-Match": order.etag },
  );
  const rows = [keep, order, thread, late];
  const before = await seed.snapshot(rows);
  const rejected = await commit(page, 409);
  expect(await rejected.json()).toMatchObject({ code: "profile_impact_required" });
  await expect(dialog(page).getByRole("alert")).toContainText("Review changes again");
  await expect(replacement(page, late)).toBeVisible();
  await expect(confirm(page)).toBeDisabled();
  expect(await seed.snapshot(rows)).toEqual(before);
  await expect(replacement(page, order)).toHaveValue("inherit");
  await expect(replacement(page, thread)).toHaveValue(seed.original);
  const final = page.waitForResponse(
    (res) =>
      res.url().endsWith(changes + "/preview") &&
      res.request().postData()?.includes(late.id) === true,
  );
  await replacement(page, late).selectOption("inherit");
  const response = await final;
  const analysis: ProfileImpact = await response.json();
  expect(analysis.complete).toBe(true);
  expect(analysis.confirmation).toBeTruthy();
  const accepted = await commit(page);
  expect(await accepted.request().headerValue("If-Match")).toBe(analysis.etag);
  expect(accepted.request().postDataJSON()).toEqual({
    change: response.request().postDataJSON(),
    confirmation: analysis.confirmation,
  });
  expect(response.request().postDataJSON()).toEqual({
    action: "transfer_profile",
    profile_id: seed.shared.id,
    owning_team_id: seed.x,
    default_profile_id: seed.original,
    replacements: [
      { route_id: order.id, profile_id: null },
      { route_id: thread.id, profile_id: seed.original },
      { route_id: late.id, profile_id: null },
    ],
  });
  const after = await seed.snapshot(rows);
  expect(after.org.default_message_profile_id).toBe(seed.original);
  expect(after.profile.owning_team_id).toBe(seed.x);
  expect(after.routes[0]).toEqual(before.routes[0]);
  expect(after.routes[1]).toMatchObject({
    description: "Other session",
    message_profile: { profile_id: null },
  });
  expect(after.routes[1]?.message_profile?.route_override).toBeUndefined();
  expect(after.routes[2]?.message_profile).toEqual({ profile_id: seed.original });
  expect(after.routes[3]?.message_profile).toEqual({ profile_id: null });
  expect(after.orgAudit.length).toBe(before.orgAudit.length + 1);
  expect(after.profileAudit.length).toBe(before.profileAudit.length + 1);
  for (const [index, entries] of before.routesAudit.entries())
    expect(after.routesAudit[index]).toHaveLength(entries.length + (index === 0 ? 0 : 1));
  await expect(
    page.getByTestId("message-profile").filter({ hasText: seed.shared.name }),
  ).toContainText(teamX);
});

test("a now-compatible Route drops only its replacement and retains the new default", async ({
  page,
}) => {
  await seed.setDefault(seed.shared.id);
  const moved = await seed.add("Moved", seed.y, { profile_id: seed.shared.id });
  const other = await seed.add("Retained", null, { profile_id: seed.shared.id });
  await signInAdmin(page);
  await openCatalogue(page);
  await button(page, "Transfer profile").click();
  await dialog(page).getByLabel("New owner", { exact: true }).selectOption(seed.x);
  const replacementDefault = dialog(page).getByLabel("Replacement Organization default");
  await replacementDefault.selectOption(seed.original);
  await replacement(page, moved).selectOption("inherit");
  await replacement(page, other).selectOption(seed.original);
  await expect(confirm(page)).toBeEnabled();
  await apply(admin, { action: "change_route_owner", route_id: moved.id, owning_team_id: seed.x });
  const before = await seed.snapshot([moved, other]);
  const obsolete = page.waitForResponse(
    (res) => res.url().endsWith(changes + "/preview") && res.status() === 422,
  );
  const refused = await commit(page, 409);
  await obsolete;
  await expect(dialog(page).getByRole("alert")).toContainText("Review changes again");
  await expect(affected(page, moved)).toContainText("Keep the current choice");
  await expect(replacement(page, moved)).toHaveCount(0);
  await expect(replacementDefault).toHaveValue(seed.original);
  await expect(replacement(page, other)).toHaveValue(seed.original);
  await expect(confirm(page)).toBeEnabled();
  expect(await seed.snapshot([moved, other])).toEqual(before);
  const accepted = await commit(page);
  expect(accepted.request().postDataJSON().confirmation).not.toBe(
    refused.request().postDataJSON().confirmation,
  );
  expect(accepted.request().postDataJSON().change).toEqual({
    action: "transfer_profile",
    profile_id: seed.shared.id,
    owning_team_id: seed.x,
    default_profile_id: seed.original,
    replacements: [{ route_id: other.id, profile_id: seed.original }],
  });
  expect(await seed.read(moved)).toEqual(before.routes[0]);
  expect((await seed.read(other)).message_profile?.profile_id).toBe(seed.original);
  expect((await seed.organization()).default_message_profile_id).toBe(seed.original);
});

test("default pins an order, resets Thread and leaves clean and explicit Routes unchanged", async ({
  page,
}) => {
  await seed.setDefault(seed.shared.id);
  const pin = await seed.add("Pin", seed.x, { profile_id: null, route_override: seed.order });
  const reset = await seed.add("Reset", null, { profile_id: null, route_channels: seed.thread });
  const clean = await seed.add("Follow", null, { profile_id: null });
  const keep = await seed.add("Explicit", seed.y, { profile_id: seed.shared.id });
  await signInAdmin(page);
  await chooseDefault(page, seed.original);
  await expect(affected(page, clean)).toContainText("Follow the new default");
  await expect(affected(page, keep)).toContainText("Keep the current choice");
  await expect(affected(page, pin).getByRole("checkbox")).not.toBeChecked();
  await affected(page, reset).getByRole("checkbox").check();
  await expect(affected(page, reset)).toContainText("clear all local presentation settings");
  const saved = await commit(page);
  expect(saved.request().postDataJSON()).toMatchObject({
    change: {
      action: "change_default",
      default_profile_id: seed.original,
      reset_route_ids: [reset.id],
    },
  });
  expect((await seed.read(pin)).message_profile).toEqual({
    ...pin.message_profile,
    profile_id: seed.shared.id,
  });
  expect((await seed.read(reset)).message_profile).toEqual({ profile_id: null });
  expect((await seed.read(clean)).etag).toBe(clean.etag);
  expect((await seed.read(keep)).etag).toBe(keep.etag);
});

async function ownLabels(route: Route, names: string[]) {
  const { name, matchers, group_key, policy, etag } = route;
  return admin.call<Route>(
    "PUT",
    routes + "/" + route.id,
    {
      name,
      matchers,
      group_key,
      policy,
      owning_team_id: route.owning_team?.id ?? null,
      own_message_labels: true,
      message_labels: names,
    },
    { "If-Match": etag },
  );
}

for (const clear of [false, true]) {
  test(
    "own label removals survive a compatible owner change, clear all " + clear,
    async ({ page }) => {
      const route = await ownLabels(await seed.add("Labels", null, { profile_id: seed.original }), [
        "pod",
        "cluster",
      ]);
      await signInAdmin(page);
      await openRoute(page, route);
      await button(page, "Remove cluster from the message").click();
      if (clear) await button(page, "Remove pod from the message").click();
      const expected = clear ? [] : ["pod"];
      await page.getByLabel("Owning Team", { exact: true }).selectOption(seed.x);
      await button(page, "Save").click();
      await commit(page);
      const fresh = await seed.read(route);
      expect(fresh.owning_team?.id).toBe(seed.x);
      expect(fresh.message_labels).toEqual(["pod", "cluster"]);
      await expect(page.getByTestId("message-label")).toHaveText(expected);
      if (clear) await expect(page.getByTestId("message-labels-empty")).toBeVisible();
      const put = page.waitForRequest(
        (req) => req.method() === "PUT" && req.url().endsWith(routes + "/" + route.id),
      );
      await button(page, "Save").click();
      const request = await put;
      expect(await request.headerValue("If-Match")).toBe(fresh.etag);
      expect(request.postDataJSON()).toMatchObject({
        own_message_labels: true,
        message_labels: expected,
      });
      await expect(page).toHaveURL(/\/routes$/);
      expect(await seed.read(route)).toMatchObject({
        own_message_labels: true,
        message_labels: expected,
      });
    },
  );
}

async function changeOwnerWithDraftReset(
  page: Page,
  route: Route,
  concurrentEdit?: (current: Route) => Promise<Route>,
) {
  await signInAdmin(page);
  await openRoute(page, route);
  await expect(page.getByTestId("message-label")).toHaveText(route.message_labels);
  await page
    .getByTestId("message-labels")
    .getByRole("button", { name: "Reset to default" })
    .click();
  await page.locator("#route-description").fill("Unsaved draft");
  await page.getByLabel("Owning Team", { exact: true }).selectOption(seed.x);
  await button(page, "Save").click();
  await expect(confirm(page)).toBeEnabled();
  const applied = page.waitForResponse(
    (res) => res.url().endsWith(changes) && res.request().method() === "POST",
  );
  let second: Promise<Route> | undefined;
  const puts: Request[] = [];
  await page.route("**" + routes + "/" + route.id, async (request) => {
    if (concurrentEdit && request.request().method() === "GET") {
      await applied;
      second ??= seed.read(route).then(concurrentEdit);
      await second;
    } else if (request.request().method() === "PUT") puts.push(request.request());
    await request.continue();
  });
  const result: ProfileImpact = await (await commit(page)).json();
  await expect(page.locator("#route-description")).toHaveValue("Unsaved draft");
  await expect(page.getByTestId("message-labels-unknown")).toBeVisible();
  const conflict = page.getByText("This route was changed elsewhere.", { exact: true });
  if (concurrentEdit) {
    await expect(conflict).toBeVisible();
    await expect(button(page, "Save")).toBeDisabled();
    await page.locator("#route-name").press("Enter");
  } else {
    await expect(button(page, "Save")).toBeEnabled();
    await expect(conflict).toHaveCount(0);
  }
  expect(puts).toEqual([]);
  return { result, puts, second: await second };
}

test("a second label save before the delayed owner read leaves the first draft stale", async ({
  page,
}) => {
  const route = await ownLabels(await seed.add("Label race", null, { profile_id: seed.original }), [
    "pod",
    "cluster",
  ]);
  await changeOwnerWithDraftReset(page, route, (fresh) => ownLabels(fresh, ["zone"]));
  expect(await seed.read(route)).toMatchObject({
    owning_team: { id: seed.x },
    own_message_labels: true,
    message_labels: ["zone"],
  });
});

function overrideLabels(route: Route, id: string, label: string) {
  const { name, matchers, group_key, policy, etag } = route;
  return admin.call<Route>(
    "PUT",
    routes + "/" + route.id,
    {
      name,
      matchers,
      group_key,
      policy,
      owning_team_id: route.owning_team?.id ?? null,
      message_profile: { route_override: { changes: [{ id, settings: { labels: [label] } }] } },
    },
    { "If-Match": etag },
  );
}

for (const concurrent of [false, true]) {
  test(
    "Compact projected labels after a compatible owner change, concurrent edit " + concurrent,
    async ({ page }) => {
      const list = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
      const preset = list.items.find((item) => item.system_key === "compact");
      if (!preset) throw new Error("Missing Compact");
      const compact = await admin.call<MessageProfile>("GET", profiles + "/" + preset.id);
      const labels = compact.document.blocks.find((block) => block.kind === "labels");
      if (!labels) throw new Error("Missing Labels");
      const initial = await ownLabels(
        await seed.add("Projected", null, { profile_id: compact.id }),
        ["pod"],
      );
      await overrideLabels(initial, labels.id, "zone");
      const route = await seed.read(initial);
      expect(route).toMatchObject({ own_message_labels: true, message_labels: ["zone"] });
      const { result, puts, second } = await changeOwnerWithDraftReset(
        page,
        route,
        concurrent ? (fresh) => overrideLabels(fresh, labels.id, "pod") : undefined,
      );
      expect(result.routes.find((row) => row.id === route.id)).toMatchObject({
        effect: "owner",
        etag: route.etag,
        before: { message_labels: ["pod"] },
        after: {
          message_labels: ["pod"],
          route_override: { changes: [{ id: labels.id, settings: { labels: ["zone"] } }] },
        },
      });
      const fresh = await seed.read(route);
      expect(fresh).toMatchObject({
        owning_team: { id: seed.x },
        own_message_labels: true,
        message_labels: [concurrent ? "pod" : "zone"],
      });
      expect(fresh.description).toBe(route.description);
      if (concurrent) {
        expect(fresh.etag).toBe(second?.etag);
        expect(puts).toHaveLength(0);
        return;
      }
      await button(page, "Save").click();
      await expect(page).toHaveURL(/\/routes$/);
      expect(puts).toHaveLength(1);
      expect(await puts[0]?.headerValue("If-Match")).toBe(fresh.etag);
      expect(puts[0]?.postDataJSON()).toMatchObject({
        own_message_labels: false,
        description: "Unsaved draft",
      });
      expect(puts[0]?.postDataJSON()).not.toHaveProperty("message_labels");
      expect(await seed.read(route)).toMatchObject({
        own_message_labels: false,
        description: "Unsaved draft",
      });
    },
  );
}

test("Route owner removal and replacement are atomic, only the next Save writes the description", async ({
  page,
}) => {
  await apply(admin, {
    action: "transfer_profile",
    profile_id: seed.shared.id,
    owning_team_id: seed.x,
  });
  const r = await seed.add("Owner", seed.x, {
    profile_id: seed.shared.id,
    route_channels: seed.thread,
  });
  await signInAdmin(page);
  await openRoute(page, r);
  const description = page.locator("#route-description");
  const owner = page.getByLabel("Owning Team", { exact: true });
  const puts: string[] = [];
  page.on("request", (request) => {
    if (request.method() === "PUT" && request.url().endsWith(routes + "/" + r.id))
      puts.push(request.headers()["if-match"] ?? "");
  });
  await description.fill("Separate change");
  await owner.selectOption("");
  await button(page, "Save").click();
  await expect(dialog(page)).toContainText("Other edits stay in the form");
  await expect(confirm(page)).toBeDisabled();
  await replacement(page, r).selectOption("inherit");
  await button(page, "Cancel").click();
  await expect(description).toHaveValue("Separate change");
  expect((await seed.read(r)).etag).toBe(r.etag);
  await button(page, "Save").click();
  await replacement(page, r).selectOption("inherit");
  const response = await commit(page);
  expect(response.request().postDataJSON()).toMatchObject({
    change: {
      action: "change_route_owner",
      route_id: r.id,
      owning_team_id: null,
      replacements: [{ route_id: r.id, profile_id: null }],
    },
  });
  const fresh = await seed.read(r);
  expect(fresh.owning_team).toBeNull();
  expect(fresh.description).toBe(r.description);
  expect(fresh.message_profile).toEqual({ profile_id: null });
  expect(puts).toEqual([]);
  await expect(owner).toHaveValue("");
  await expect(description).toHaveValue("Separate change");
  await button(page, "Save").click();
  await expect(page).toHaveURL(/\/routes$/);
  expect(puts).toEqual([fresh.etag]);
  expect((await seed.read(r)).description).toBe("Separate change");
  await page.goto("/teams/" + seed.x);
  await button(page, "Delete Team").click();
  await expect(dialog(page)).toContainText(seed.shared.name);
  await expect(dialog(page).getByRole("button", { name: "Delete Team" })).toBeDisabled();
  await button(page, "Cancel").click();
  await openCatalogue(page);
  await button(page, "Transfer profile").click();
  await dialog(page).getByLabel("New owner", { exact: true }).selectOption("organization");
  await commit(page);
  expect((await seed.profile()).owning_team_id).toBeNull();
  await page.goto("/teams/" + seed.x);
  await button(page, "Delete Team").click();
  await dialog(page).getByRole("button", { name: "Delete Team" }).click();
  await expect(page).toHaveURL(/\/teams$/);
});

test("assign and restore inheritance on the same Route, delete another active assignment", async ({
  page,
}) => {
  const r = await seed.add("Assign", null, {
    profile_id: seed.shared.id,
    route_channels: seed.thread,
  });
  await signInAdmin(page);
  await openRoute(page, r);
  for (const choice of ["inherit", seed.shared.id]) {
    const before = await seed.read(r);
    await button(page, "Assign Message profile").click();
    await dialog(page).getByLabel("Message profile for this Route").selectOption(choice);
    const response = await commit(page);
    expect(await response.request().headerValue("If-Match")).toBe(before.etag);
    const id = choice === "inherit" ? null : choice;
    expect(response.request().postDataJSON()).toMatchObject({
      change: { action: "assign_route", profile_id: id, route_id: r.id },
    });
    expect((await seed.read(r)).message_profile).toEqual({ profile_id: id });
  }
  await openCatalogue(page);
  await button(page, "Delete profile").click();
  await expect(confirm(page)).toBeDisabled();
  await replacement(page, r).selectOption("inherit");
  await commit(page);
  await expect(button(page, seed.shared.name)).toHaveCount(0);
  expect((await seed.read(r)).message_profile).toEqual({ profile_id: null });
});

test("the Team delete request still checks a new unused profile after the dialog opens", async ({
  page,
}) => {
  await signInAdmin(page);
  await page.goto("/teams/" + seed.x);
  await button(page, "Delete Team").click();
  const remove = dialog(page).getByRole("button", { name: "Delete Team" });
  await expect(remove).toBeEnabled();
  const path = "/api/v1/teams/" + seed.x;
  await page.route("**" + path, async (request) => {
    if (request.request().method() === "DELETE") {
      await apply(admin, {
        action: "transfer_profile",
        profile_id: seed.shared.id,
        owning_team_id: seed.x,
      });
    }
    await request.continue();
  });
  const response = page.waitForResponse(
    (answer) => answer.url().endsWith(path) && answer.request().method() === "DELETE",
  );
  await remove.click();
  const answer = await response;
  expect(answer.status()).toBe(409);
  expect(await answer.json()).toMatchObject({ code: "team_in_use" });
  await expect(dialog(page)).toContainText(seed.shared.name);
  await expect(remove).toBeDisabled();
  expect(await admin.call("GET", path)).toMatchObject({ id: seed.x });
});

test("a clean deletion removes only the saved occurrence and its dependent channel settings", async ({
  page,
}) => {
  const r = await seed.add("Remove", null, {
    profile_id: seed.shared.id,
    route_channels: {
      telegram: {
        ...seed.thread.telegram,
        changes: [{ id: seed.labels.id, settings: { enabled: false } }],
      },
    },
  });
  await signInAdmin(page);
  await page.goto("/message-profiles/" + seed.shared.id);
  await page.locator('#profile-structure [data-block="' + seed.labels.id + '"]').click();
  await button(page, "Remove block").click();
  await expect(affected(page, r)).toContainText(seed.labels.id);
  const response = await commit(page);
  expect(response.request().postDataJSON()).toMatchObject({
    change: { action: "delete_block", profile_id: seed.shared.id, block_id: seed.labels.id },
  });
  expect((await seed.profile()).document.blocks).toEqual(
    seed.shared.document.blocks.filter((block) => block.id !== seed.labels.id),
  );
  expect((await seed.read(r)).message_profile?.route_channels).toEqual(seed.thread);
  await expect(
    page.locator('#profile-structure [data-block="' + seed.labels.id + '"]'),
  ).toHaveCount(0);
});

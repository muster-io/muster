// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, type Page, test } from "@playwright/test";

import type {
  MessageProfile,
  MessageProfileDraft,
  MessageProfileList,
  MessageProfilePreview,
  Route,
  RouteInput,
  RouteTemplates,
  TemplatePreviewRequest,
} from "../src/api/gen/model";
import { profiles, routes } from "./message-block-fixtures";
import {
  alertSample,
  bridgeName,
  dropOverrides,
  posts,
  runbook,
  seedBridgeTimeout,
  seedTransfer,
  templates,
  transferName,
} from "./profile-override-fixtures";
import { type Api, adminApi, advance, shot, signInAdmin } from "./support";

test.describe.configure({ mode: "serial" });
type Slot = keyof RouteTemplates;
let admin: Api;
let seed: Awaited<ReturnType<typeof seedTransfer>>;
let groupId: string;
const originalGroup = "BeforeTemplateTransfer";
const futureGroup = "AfterTemplateTransfer";
const path = () => routes + "/" + seed.route.id;
const readRoute = () => admin.call<Route>("GET", path());
const profile = (id: string) => admin.call<MessageProfile>("GET", profiles + "/" + id);
const name = (slot: Slot) => transferName + " · " + slot;
const button = (page: Page, label: string) =>
  page.getByRole("button", { name: label, exact: true });
const dialog = (page: Page) => page.getByRole("dialog");
const before = (page: Page) => page.getByTestId("transfer-before");
const after = (page: Page) => page.getByTestId("transfer-after");
const moved = { root_message: "MovedRoot", line: "MovedLine", ack_timeout_notice: "MovedTimeout" };
const labels = {
  root_message: "Root message",
  line: "Alert line",
  ack_timeout_notice: "Ack timeout notice",
};

async function open(page: Page, slot: Slot) {
  await page.goto("/routes/" + seed.route.id + "/message-layout?profile=true");
  await page.locator("#profile-group").selectOption(groupId);
  await button(page, "Transfer template").click();
  await page.locator("#transfer-slot").selectOption(slot);
  await expect(before(page)).toContainText(moved[slot]);
  await expect(after(page)).toContainText(moved[slot]);
}

async function copied(slot: Slot) {
  const list = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
  const saved = list.items.find((item) => item.name === name(slot));
  if (!saved) throw new Error("Missing independent Message profile");
  return profile(saved.id);
}

async function assign(page: Page, slot: Slot, id: string) {
  const initial = await readRoute();
  await button(page, "Assign " + name(slot) + " to this Route").click();
  await expect(dialog(page)).toContainText("original template is still active");
  const route = await readRoute();
  expect(route.message_profile?.profile_id).toBe(id);
  expect(route.policy.templates).toEqual(initial.policy.templates);
  return route;
}

async function disable(page: Page, slot: Slot, assigned: Route) {
  const finished = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === path() && response.request().method() === "PUT",
  );
  await button(page, "Disable the Route template for " + labels[slot]).click();
  const response = await finished;
  expect(response.status(), await response.text()).toBe(200);
  expect(response.request().headers()["if-match"]).toBe(assigned.etag);
  const body: RouteInput = response.request().postDataJSON();
  expect(body.policy.templates).toEqual({ [slot]: null });
  expect(body.message_profile).toBeUndefined();
  await expect(dialog(page)).toContainText("is off");
  const saved = await readRoute();
  expect(saved.policy.templates).toEqual({ ...assigned.policy.templates, [slot]: null });
  expect(saved.message_profile).toEqual(assigned.message_profile);
}

test.beforeAll(async () => {
  admin = await adminApi();
  seed = await seedTransfer(admin);
  groupId = await alertSample(seed.integration, originalGroup);
  await expect
    .poll(async () =>
      (await posts()).some((entry) =>
        entry.props?.attachments?.[0]?.text?.includes("MovedRoot " + originalGroup),
      ),
    )
    .toBe(true);
});

test.afterAll(async () => {
  try {
    await dropOverrides(admin, transferName);
  } finally {
    await admin.dispose();
  }
});

test("Bridge Ack Timeout links with and without a Destination in the editor and comparison", async ({
  page,
}) => {
  const title = "BridgeTimeout";
  const notice = "MovedTimeout " + title;
  try {
    const bridge = await seedBridgeTimeout(admin);
    const group = await alertSample(seed.integration, title, false, bridgeName);
    await signInAdmin(page);
    for (const enabled of [true, false]) {
      if (!enabled) {
        const parent = bridge.profile;
        await admin.call(
          "PUT",
          profiles + "/" + parent.id,
          {
            document: { ...parent.document, thread: { links_enabled: false } },
          },
          { "If-Match": parent.etag },
        );
      }
      await page.goto("/routes/" + bridge.route.id + "/message-layout?profile=true");
      await page.locator("#profile-group").selectOption(group);
      await page.locator("#editing-channel").selectOption("bridge");
      await page.locator("#editing-message").selectOption("thread");
      for (const target of [undefined, bridge.destination.id]) {
        for (const comparison of [false, true]) {
          const read = page.waitForResponse((response) => {
            if (new URL(response.url()).pathname !== "/api/v1/message-profile-previews")
              return false;
            const draft: MessageProfileDraft = response.request().postDataJSON();
            return (
              draft.channel === "bridge" &&
              draft.event === "ack_timeout" &&
              draft.alert_group_id === group &&
              draft.destination_id === target
            );
          });
          if (comparison) await button(page, "Transfer template").click();
          else if (target) await page.locator("#profile-target").selectOption(target);
          else await page.locator("#thread-event").selectOption("ack_timeout");
          const response = await read;
          expect(response.status(), await response.text()).toBe(200);
          const result: MessageProfilePreview = await response.json();
          expect(result.format).toBe("commonmark");
          expect(result.budget.basis).toBe(target ? "payload" : "bridge_floor");
          expect(result.thread.links_enabled).toBe(enabled);
          expect(
            result.sections
              .flatMap((item) => item.links?.items ?? [])
              .filter((item) => item.href === runbook),
          ).toHaveLength(enabled ? 1 : 0);
          expect(result.output.match(/Runbook/g) ?? []).toHaveLength(enabled && target ? 1 : 0);
          const output = comparison ? after(page) : page.getByTestId("thread-output");
          await expect(output).toContainText(notice);
          expect((await output.innerText()).match(/Runbook/g) ?? []).toHaveLength(enabled ? 1 : 0);
          if (comparison) {
            await expect(before(page)).toContainText(notice);
            await button(page, "Cancel").click();
          }
        }
      }
    }
    await alertSample(seed.integration, title, true, bridgeName);
  } finally {
    await dropOverrides(admin, bridgeName);
  }
});

test("a cancelled transfer compares the same group on both sides and keeps all three Route templates", async ({
  page,
}) => {
  await signInAdmin(page);
  const writes: string[] = [];
  const old: TemplatePreviewRequest[] = [];
  const drafts: MessageProfileDraft[] = [];
  page.on("request", (request) => {
    const url = new URL(request.url()).pathname;
    if (url === "/api/v1/template-previews") old.push(request.postDataJSON());
    if (url === "/api/v1/message-profile-previews") drafts.push(request.postDataJSON());
    if ((url === profiles || url === path()) && request.method() !== "GET") writes.push(url);
  });
  await open(page, "root_message");
  await expect(before(page)).toContainText(originalGroup);
  await expect(after(page)).toContainText(originalGroup);
  await expect(page.locator('#transfer-target option[value="local"]')).toHaveCount(0);
  const expected = {
    alert_group_id: groupId,
    route_id: seed.route.id,
    language: seed.route.policy.language,
  };
  expect(old.at(-1)).toMatchObject({
    ...expected,
    kind: "root_message",
    template: templates.root_message,
    format: "markdown",
  });
  expect(
    drafts.find((draft) => draft.document?.blocks.some((block) => block.kind === "custom_text")),
  ).toMatchObject({
    ...expected,
    profile_etag: seed.compact.etag,
    route_etag: seed.route.etag,
    channel: "mattermost",
  });
  await shot(page, "transfer-root-comparison");
  await button(page, "Cancel").click();
  await page.reload();
  await expect(button(page, "Transfer template")).toBeEnabled();
  expect(writes).toEqual([]);
  expect((await readRoute()).policy.templates).toEqual(templates);
  expect((await readRoute()).etag).toBe(seed.route.etag);
});

test("a saved independent profile can be assigned after reopening. A 412 keeps the original slot active", async ({
  page,
}) => {
  await signInAdmin(page);
  const slot = "root_message";
  await open(page, slot);
  await page.locator("#transfer-name").fill(name(slot));
  await button(page, "Save independent profile").click();
  await expect(dialog(page)).toContainText("The Route and its template are unchanged");
  const copy = await copied(slot);
  expect(copy.system_key).toBeNull();
  expect(
    copy.document.blocks.some(
      (block) => block.kind === "custom_text" && block.settings.template === templates.root_message,
    ),
  ).toBe(true);
  expect((await readRoute()).etag).toBe(seed.route.etag);
  await page.reload();
  await open(page, slot);
  await page.locator("#transfer-target").selectOption("existing");
  await page.locator("#transfer-existing").selectOption(copy.id);
  const assigned = await assign(page, slot, copy.id);
  await page.route("**" + path(), async (intercept) => {
    if (intercept.request().method() === "PUT") {
      const { name: title, matchers, group_key, policy } = assigned;
      await admin.call(
        "PUT",
        path(),
        { name: title, matchers, group_key, policy, description: "Another session" },
        { "If-Match": assigned.etag },
      );
    }
    await intercept.continue();
  });
  const conflict = page.waitForResponse(
    (response) => response.status() === 412 && response.request().method() === "PUT",
  );
  await button(page, "Disable the Route template for Root message").click();
  await conflict;
  await expect(dialog(page)).toContainText("restart the comparison");
  await expect(after(page)).toContainText("MovedRoot");
  expect((await readRoute()).policy.templates).toEqual(templates);
  expect((await readRoute()).message_profile?.profile_id).toBe(copy.id);
});

test("reopening a matching template requires explicit review before disabling just the original Root", async ({
  page,
}) => {
  await signInAdmin(page);
  await open(page, "root_message");
  await expect(button(page, "Disable the Route template for Root message")).toHaveCount(0);
  await page.locator("#transfer-target").selectOption("assigned");
  await expect(after(page)).toContainText("MovedRoot");
  await disable(page, "root_message", await readRoute());
});

for (const slot of ["line", "ack_timeout_notice"] as const) {
  test(
    "preserve the shared profile and transfer " + slot + " through its own comparison",
    async ({ page }) => {
      await signInAdmin(page);
      const initial = await readRoute();
      const parent = await profile(initial.message_profile?.profile_id ?? "");
      await open(page, slot);
      await page.locator("#transfer-name").fill(name(slot));
      await button(page, "Save independent profile").click();
      await expect(dialog(page)).toContainText("The Route and its template are unchanged");
      const copy = await copied(slot);
      expect(copy.id).not.toBe(parent.id);
      expect((await profile(parent.id)).etag).toBe(parent.etag);
      if (slot === "line") {
        expect(
          copy.document.blocks.find((block) => block.kind === "alerts")?.settings,
        ).toMatchObject({
          format: "d",
          template: templates.line,
          enabled: true,
        });
      } else {
        expect(copy.document.ack_timeout_notice).toBe(templates.ack_timeout_notice);
        expect(JSON.stringify(copy.document.thread ?? {})).not.toContain("MovedTimeout");
      }
      expect(
        copy.document.blocks.find((block) => block.kind === "custom_text")?.settings.template,
      ).toBe(templates.root_message);
      const assigned = await assign(page, slot, copy.id);
      await disable(page, slot, assigned);
    },
  );
}

test("a new Alert Group uses transferred Root, Line and Ack Timeout while the other Route keeps Compact", async ({
  page,
}) => {
  const saved = await readRoute();
  expect(saved.policy.templates).toEqual({
    root_message: null,
    line: null,
    ack_timeout_notice: null,
  });
  const sibling = await admin.call<Route>("GET", routes + "/" + seed.sibling.id);
  expect(sibling.etag).toBe(seed.sibling.etag);
  expect(sibling.policy.templates).toEqual(templates);
  expect(sibling.message_profile?.profile_id).toBe(seed.compact.id);
  expect((await profile(seed.compact.id)).etag).toBe(seed.compact.etag);
  await alertSample(seed.integration, originalGroup, true);
  const id = await alertSample(seed.integration, futureGroup);
  const root = async () =>
    (await posts()).find(
      (post) =>
        !post.root_id && post.props?.attachments?.[0]?.title_link?.endsWith("/alert-groups/" + id),
    );
  await expect
    .poll(async () => (await root())?.props?.attachments?.[0]?.text)
    .toContain("MovedRoot " + futureGroup);
  const sent = await root();
  const attachment = sent?.props?.attachments?.[0];
  expect(attachment?.title).toContain(futureGroup);
  expect(attachment?.text).toContain("MovedLine east");
  expect(attachment?.text).toContain("MovedLine west");
  expect(attachment?.actions?.length).toBeGreaterThan(0);
  await advance(121);
  const notice = "MovedTimeout " + futureGroup;
  const timeout = async () =>
    (await posts()).find((post) => post.root_id === sent?.id && post.message.includes(notice));
  await expect.poll(async () => (await timeout())?.message, { timeout: 30_000 }).toContain(runbook);
  const delivered = (await timeout())?.message;
  expect(delivered).toContain("Runbook");
  await signInAdmin(page);
  await page.goto("/routes/" + seed.route.id + "/message-layout?profile=true");
  await page.locator("#profile-group").selectOption(id);
  await page.locator("#editing-message").selectOption("thread");
  await page.locator("#thread-event").selectOption("ack_timeout");
  const read = page.waitForResponse((response) => {
    if (new URL(response.url()).pathname !== "/api/v1/message-profile-previews") return false;
    const draft: MessageProfileDraft = response.request().postDataJSON();
    return (
      draft.event === "ack_timeout" && !!draft.timeline_entry_id && draft.alert_group_id === id
    );
  });
  await page.locator("#thread-entry").selectOption({ index: 1 });
  const result: MessageProfilePreview = await (await read).json();
  expect(result.output).toBe(notice);
  const link = result.sections
    .flatMap((part) => part.links?.items ?? [])
    .find((item) => item.kind === "runbook");
  expect(link).toMatchObject({ name: "Runbook", href: runbook });
  const output = page.getByTestId("thread-output");
  await expect(output).toContainText(notice);
  await expect(output).toContainText("Runbook");
  expect((await output.innerText()).match(/Runbook/g)).toHaveLength(1);
  await shot(page, "transfer-ack-timeout");
  const links = page.getByLabel("Show links in the Thread", { exact: true });
  await links.selectOption("no");
  await expect(output).not.toContainText("Runbook");
  await expect(output).toContainText(notice);
  await links.selectOption("yes");
  await expect(output).toContainText("Runbook");
  expect((await readRoute()).etag).toBe(saved.etag);
  await alertSample(seed.integration, futureGroup, true);
});

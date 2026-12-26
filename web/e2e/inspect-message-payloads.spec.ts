// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { randomUUID } from "node:crypto";
import { text } from "node:stream/consumers";

import { expect, type Locator, type Page } from "@playwright/test";

import type { MessageProfileDraft, MessageProfilePreview } from "../src/api/gen/model";
import { test } from "./admin-language";
import {
  dropPayloads,
  expectNoNewPosts,
  quietBridge,
  seedPayloads,
} from "./message-payload-fixtures";
import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  ensureLocalUser,
  expectNoHorizontalScroll,
  shot,
  signIn,
  watchCsp,
} from "./support";
import { preview } from "./visual-message-profile-fixtures";

type Seed = Awaited<ReturnType<typeof seedPayloads>>;
type Channel = MessageProfileDraft["channel"];

async function fileContents(page: Page, panel: Locator, filename: string) {
  const next = page.waitForEvent("download");
  await panel.getByTestId("download-payload").press("Enter");
  const download = await next;
  expect(download.suggestedFilename()).toBe(filename);
  const json = await text(await download.createReadStream());
  await download.delete();
  return json;
}

async function chooseTarget(page: Page, seed: Seed, channel: Channel) {
  const target = seed.route.destinations.find((item) => item.type === channel);
  if (!target) throw new Error("Missing " + channel + " Destination");
  await page.locator("#editing-channel").selectOption(channel);
  const next = page.waitForResponse((response) => {
    if (new URL(response.url()).pathname !== preview) return false;
    const draft: MessageProfileDraft = response.request().postDataJSON();
    return draft.destination_id === target.id && draft.simulation?.event === "ack_timeout";
  });
  await page.locator("#profile-target").selectOption(target.id);
  const response = await next;
  expect(response.status()).toBe(200);
  expect(response.request().postDataJSON()).toMatchObject({
    route_id: seed.route.id,
    source: { alert_group_id: seed.group.id },
    channel,
    language: "en",
  });
  const result: MessageProfilePreview = await response.json();
  return result;
}

async function checkBridge(
  panel: Locator,
  payload: Record<string, unknown>,
  marker: string,
  structured: boolean,
  ru: boolean,
) {
  await panel.getByTestId("show-visual").press("Enter");
  const visual = panel.getByTestId("bridge-visual");
  await expect(visual).toContainText(marker);
  await expect(visual.locator("a, button")).toHaveCount(0);
  const parts = visual.locator("[data-bridge-block]");
  if (structured) await expect(parts.first()).toBeVisible();
  else await expect(parts).toHaveCount(0);
  await panel.getByTestId("show-body").press("Enter");
  expect(await panel.getByTestId("technical-text").textContent()).toBe(payload.body);
  await panel.getByTestId("show-layout").press("Enter");
  if (structured) {
    expect(payload.layout).toBeDefined();
    expect(await panel.getByTestId("technical-text").textContent()).toBe(
      JSON.stringify(payload.layout, null, 2),
    );
  } else {
    expect(payload.layout).toBeUndefined();
    await expect(panel.getByTestId("layout-reason")).toContainText(
      ru ? "не поддерживает структурированные блоки" : "does not support structured blocks",
    );
    await expect(panel.getByTestId("technical-text")).toHaveCount(0);
  }
}

async function checkExport(
  page: Page,
  panel: Locator,
  filename: string,
  ru: boolean,
  expected: unknown,
) {
  const toggle = panel.getByTestId("show-payload");
  await toggle.press("Enter");
  await expect(toggle).toBeFocused();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  const displayed = await panel.getByTestId("technical-text").textContent();
  if (!displayed) throw new Error("Missing Payload");
  // Check before comparing so no failed assertion prints live action data.
  expect(
    /C45SyntheticValue9|\/callbacks\/|Bearer |xoxb-|xapp-|"(?:(?:action|callback)_id|callback_data|integration|data|context|secret|signature|authorization|key_id|response_url)"\s*:/i.test(
      displayed,
    ),
  ).toBe(false);
  expect(displayed.includes("[redacted]")).toBe(true);
  expect(JSON.parse(displayed)).toEqual(expected);
  await panel.getByTestId("copy-payload").press("Enter");
  await expect(panel.getByText(ru ? "JSON скопирован." : "JSON copied.")).toBeVisible();
  const clipboard = await page.evaluate(() => navigator.clipboard.readText());
  const downloaded = await fileContents(page, panel, filename);
  for (const value of [clipboard, downloaded]) {
    expect(value).toBe(displayed);
    expect(JSON.parse(value)).toEqual(expected);
  }
  return displayed;
}

for (const structured of [true, false]) {
  test.describe(structured ? "four adapters" : "legacy Bridge", () => {
    test.describe.configure({ mode: "serial" });
    const name = "payload" + randomUUID().slice(0, 8);
    let admin: Api;
    let seed: Seed;

    test.beforeAll(async () => {
      test.setTimeout(120_000);
      admin = await adminApi();
      seed = await seedPayloads(admin, name, structured);
    });

    test.afterAll(async () => {
      try {
        await dropPayloads(admin, name);
      } finally {
        try {
          await quietBridge(admin, false);
        } finally {
          await admin.dispose();
        }
      }
    });

    for (const language of ["en", "ru"] as const) {
      const ru = language === "ru";
      test(
        "root and reply exports match the recorded requests in " + language,
        async ({ page, signInAdmin }) => {
          test.setTimeout(120_000);
          const csp = watchCsp(page);
          await signInAdmin(admin, language);
          await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
          const writes: string[] = [];
          page.on("request", (request) => {
            const path = new URL(request.url()).pathname;
            if (
              request.method() !== "GET" &&
              path !== preview &&
              /^\/api\/v1\/(?:message-profiles|message-test|destinations|routes|alert-groups)/.test(
                path,
              )
            )
              writes.push(path);
          });
          await page.setViewportSize({ width: 1280, height: 820 });
          await page.goto("/routes/" + seed.route.id + "/message-layout?profile=true");
          const source = page.locator("#preview-source");
          await source.selectOption("alert_group");
          await page.locator("#preview-number").fill(String(seed.group.number));
          await page.locator("#preview-group").selectOption(seed.group.id);
          await page.locator("#preview-event").selectOption("ack_timeout");
          const root = page.getByTestId("profile-preview");
          const reply = page.getByTestId("reply-preview");
          let last = "";
          for (const { channel } of seed.targets) {
            const result = await chooseTarget(page, seed, channel);
            const notice = seed.replies.get(channel);
            const post = seed.roots.get(channel);
            if (!notice || !post || !result.technical || !result.reply)
              throw new Error("Missing message pair");
            expect(result.reply.thread_event.kind).toBe("ack_timeout");
            if (post.keyboard) {
              const labels = result.sections.flatMap(
                (s) => s.buttons?.items.map((item) => item.label) ?? [],
              );
              expect(labels.toSorted()).toEqual(post.keyboard.toSorted());
            }
            for (const [slot, panel, capture, technical] of [
              ["root", root, post, result.technical],
              ["reply", reply, notice, result.reply.technical],
            ] as const) {
              await expect(panel).toContainText(capture.marker);
              if (channel === "bridge")
                await checkBridge(panel, technical.payload, capture.marker, structured, ru);
              const filename = `muster-${channel}-${slot}.json`;
              last = await checkExport(page, panel, filename, ru, capture.expected);
              expect(last).toBe(JSON.stringify(technical.payload, null, 2));
            }
            await expectNoHorizontalScroll(page);
          }

          // Bridge is last in both sets. Keep its selected reply and export
          // available after switching panels and collapsing the Root message.
          await page.setViewportSize({ width: 360, height: 760 });
          await page
            .getByRole("button", { name: ru ? "Предпросмотр" : "Preview", exact: true })
            .click();
          await page.getByTestId("toggle-preview-root").press("Enter");
          await expect(root).toBeHidden();
          await expect(reply.getByTestId("technical-text")).toHaveText(last);
          await page.evaluate(() => {
            Object.defineProperty(navigator, "clipboard", {
              configurable: true,
              value: {
                writeText: () => Promise.reject(new DOMException("Denied", "NotAllowedError")),
              },
            });
          });
          await reply.getByTestId("copy-payload").press("Enter");
          await expect(reply.getByText(ru ? /Браузер не смог/ : /could not copy/)).toBeVisible();
          expect(await fileContents(page, reply, "muster-bridge-reply.json")).toBe(last);
          const control = reply.getByTestId("download-payload");
          await control.evaluate((node) => node.scrollIntoView({ block: "center" }));
          await expect(control).toBeInViewport({ ratio: 1 });
          await expectNoHorizontalScroll(page);
          await shot(page, `payload-${structured ? "blocks" : "legacy"}-${language}`);
          await source.selectOption("alertmanager");
          await expect(page.getByTestId("download-payload")).toHaveCount(0);
          await expect(page.getByTestId("copy-payload")).toHaveCount(0);
          await expect(page.getByTestId("technical-text")).toHaveCount(0);
          await expect(page.getByTestId("profile-test")).toHaveCount(0);
          await expectNoNewPosts(seed);
          expect(writes).toEqual([]);
          expect(csp).toEqual([]);
        },
      );
    }

    if (structured)
      test("a viewer cannot inspect or export a payload", async ({ page }) => {
        const login = "payload-viewer";
        await ensureLocalUser(admin, login, "viewer");
        await signIn(page, login, TEAM_SPEC_PASSWORD);
        await page.goto("/message-profiles/" + seed.route.message_profile?.profile_id);
        await expect(page.getByTestId("profile-scope")).toBeVisible();
        await expect(page.getByTestId("technical-views")).toHaveCount(0);
        await expect(page.getByTestId("download-payload")).toHaveCount(0);
        await expect(page.getByTestId("copy-payload")).toHaveCount(0);
      });
  });
}

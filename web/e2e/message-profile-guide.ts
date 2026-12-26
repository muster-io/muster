// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { readFile } from "node:fs/promises";

import { expect, type Locator, type Page } from "@playwright/test";

import type { MessageProfile, MessageTestTarget } from "../src/api/gen/model";
import { dropPayloads, quietBridge } from "./message-payload-fixtures";
import { type Api, connectionNamed, removeNamed } from "./support";
import { channels, profiles } from "./visual-message-profile-fixtures";

export const practice = "Queue practice";
const guideChannel = { mattermost: "Mattermost", bridge: "Bridge" };
export type GuideChannel = keyof typeof guideChannel;
const destinations = "/api/v1/destinations";

export async function guideExample() {
  const file = new URL("../../docs/configure/message-profiles.md", import.meta.url);
  const source = await readFile(file, "utf8");
  const section = source.split("### Try the three preview sources")[1]?.split("\n### ")[0];
  const example = section?.split("```json\n")[1]?.split("\n```")[0];
  if (!example) throw new Error("Missing webhook example in the Message profiles guide");
  return example;
}

// A Custom text block gives both fakes an identifiable Root message. An
// earlier bridge cannot describe this presentation with its four blocks.
export async function prepareGuide(admin: Api) {
  await quietBridge(admin, false);
  const profile = await admin.call<MessageProfile>("POST", profiles, {
    name: practice,
    document: {
      blocks: [
        { id: "MB000000000001", kind: "heading", settings: {} },
        { id: "MB000000000002", kind: "custom_text", settings: { text: practice } },
        { id: "MB000000000003", kind: "buttons", settings: {} },
      ],
    },
  });
  const targets = { mattermost: "", bridge: "" };
  for (const { channel, tab, address } of channels) {
    if (channel !== "mattermost" && channel !== "bridge") continue;
    const { destination } = await admin.call<{ destination: { id: string } }>(
      "POST",
      destinations,
      {
        type: channel,
        name: practice + " · " + tab,
        connection_id: await connectionNamed(admin, "Example " + tab),
        channel_id: address,
        is_test: channel === "bridge",
        ...(channel === "mattermost" && { team_id: "team-dev" }),
        mention_entries: [],
        limiter: { limit: 30, per_seconds: 1 },
      },
    );
    targets[channel] = destination.id;
  }
  return { profile, targets };
}

export async function dropGuide(admin: Api) {
  for (const tab of Object.values(guideChannel))
    await removeNamed(admin, destinations, practice + " · " + tab, "?limit=500");
  await dropPayloads(admin, practice);
}

export async function chooseGuideTarget(
  page: Page,
  setup: Awaited<ReturnType<typeof prepareGuide>>,
  channel: GuideChannel,
) {
  await page.goto("/message-profiles/" + setup.profile.id);
  await page.locator("#editing-channel").selectOption(channel);
  await page.locator("#profile-language").selectOption("en");
  await page.locator("#profile-target").selectOption(setup.targets[channel]);
}

export async function useGuideExample(page: Page) {
  await page.locator("#preview-source").selectOption("alertmanager");
  await page.locator("#preview-json").fill(await guideExample());
  await page.locator("#preview-event").selectOption("reminder");
  await expect(page.getByTestId("reply-preview")).toBeVisible();
  await expect(page.getByTestId("profile-test")).toHaveCount(0);
}

export const testPanel = (page: Page) => page.getByTestId("editor-tests");

export async function activate(control: Locator) {
  await expect(control).toBeEnabled();
  await control.focus();
  await expect(control).toBeFocused();
  await control.press("Enter");
}

export function editorAction(page: Page, name: string) {
  return testPanel(page).getByRole("button", { name, exact: true });
}

export async function checkGuideAddress(page: Page, ru: boolean, ordinary: boolean) {
  const result = page.waitForResponse((res) =>
    res.url().endsWith("/api/v1/message-test-targets/preview"),
  );
  await activate(editorAction(page, ru ? "Проверить адрес для теста" : "Check test address"));
  const response = await result;
  expect(response.status()).toBe(200);
  const target: MessageTestTarget = await response.json();
  expect(target.confirmation_required).toBe(ordinary);
  const panel = testPanel(page);
  const address = panel.getByTestId("editor-test-address");
  for (const part of [
    target.destination_name,
    target.connection_id,
    target.chat_id,
    target.team_id,
  ])
    if (part) await expect(address).toContainText(part);
  const open = editorAction(page, ru ? "Начать сеанс тестирования" : "Open test session");
  const consent = panel.getByRole("checkbox");
  if (ordinary) {
    await expect(open).toBeDisabled();
    await expect(consent).not.toBeChecked();
    await consent.press("Space");
    await expect(consent).toBeChecked();
  } else await expect(consent).toHaveCount(0);
  await activate(open);
  await expect(
    editorAction(page, ru ? "Отправить · Корневое сообщение" : "Send Root message"),
  ).toBeVisible();
  return target;
}

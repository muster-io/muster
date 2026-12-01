// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Show the payload" of the message layout editor's preview in a real browser (C-38.FR-12, AC-10): the exact payload of
// each messenger — the Mattermost attachment, the Slack blocks, the Telegram HTML with the inline keyboard, the Bridge
// body with its `layout` and `buttons` — as text, never as markup, in a box that scrolls inside itself at 360 px; the
// labels of the payload's buttons, row by row — in English and Russian.

import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { TemplatePreviewResult } from "../api/gen/model";
import i18n from "../i18n";
import { type PreviewMarkup, messageLayout, previewResult } from "../test/fixtures/message-layout";
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { MessageLayoutPayload, payloadButtons, payloadText } from "./message-layout-payload";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("payloadButtons", () => {
  test.each<[PreviewMarkup, string[][]]>([
    ["markdown", [["Acknowledge", "Resolve", "Snooze 1h"]]],
    ["mrkdwn", [["Acknowledge", "Resolve", "Snooze 1h"]]],
    ["html", [["Acknowledge", "Resolve"], ["Snooze 1h"]]],
    ["commonmark", [["Acknowledge", "Resolve", "Snooze 1h"]]],
  ])("reads the buttons of the %s payload row by row", (markup, rows) => {
    expect(payloadButtons(previewResult(markup), markup)).toEqual(rows);
  });

  test("has none without a payload, and skips what is not a button", () => {
    expect(payloadButtons(previewResult("markdown", { payload: null }), "markdown")).toEqual([]);
    const odd = previewResult("mrkdwn", {
      payload: { slack_blocks: [{ type: "actions", elements: [{ type: "button" }, "x"] }] },
    });
    expect(payloadButtons(odd, "mrkdwn")).toEqual([]);
  });
});

describe("payloadText", () => {
  test("is the Mattermost attachment, the Slack blocks and the Bridge body as JSON", () => {
    const mm = previewResult("markdown");
    expect(JSON.parse(payloadText(mm, "markdown"))).toEqual(mm.payload?.mattermost_attachment);
    const slack = previewResult("mrkdwn");
    expect(JSON.parse(payloadText(slack, "mrkdwn"))).toEqual(slack.payload?.slack_blocks);
    const bridge = previewResult("commonmark");
    expect(JSON.parse(payloadText(bridge, "commonmark"))).toEqual({
      body: bridge.output,
      layout: bridge.layout,
      buttons: bridge.payload?.bridge_buttons,
    });
  });

  test("is the Telegram HTML as it is, then its inline keyboard", () => {
    const tg = previewResult("html");
    const [html, keyboard] = payloadText(tg, "html").split("\n\n");
    expect(html).toBe(tg.payload?.telegram_html);
    expect(JSON.parse(keyboard ?? "")).toEqual({ inline_keyboard: tg.payload?.telegram_keyboard });
  });

  test("a template Route sends a bridge no layout", () => {
    const bridge = previewResult("commonmark", { layout: null });
    const shown: unknown = JSON.parse(payloadText(bridge, "commonmark"));
    expect(shown).toMatchObject({ layout: null });
  });
});

async function renderPayload(result: TemplatePreviewResult, markup: PreviewMarkup, width = 360) {
  await render(
    <I18nextProvider i18n={i18n}>
      <div style={{ width }} data-testid="frame">
        <MessageLayoutPayload id="p" result={result} markup={markup} />
      </div>
    </I18nextProvider>,
  );
}

describe("Show the payload", () => {
  test("reveals the exact payload in a box that scrolls inside itself", async () => {
    // A long line, as a Slack block's text can be, longer than the box is wide.
    const result = previewResult("mrkdwn", {
      payload: {
        slack_blocks: [
          { type: "section", text: { type: "mrkdwn", text: `pod: ${"checkout-api-".repeat(30)}` } },
        ],
      },
    });
    await renderPayload(result, "mrkdwn");
    const toggle = page.getByRole("button", { name: "Show the payload" });
    await expect.element(toggle).toHaveAttribute("aria-expanded", "false");
    expect(page.getByTestId("layout-payload").elements()).toHaveLength(0);
    await toggle.click();
    const box = page.getByRole("region", { name: "The payload Slack receives" });
    await expect.element(box).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "Hide the payload" }))
      .toHaveAttribute("aria-expanded", "true");
    expect(JSON.parse(box.element().textContent ?? "")).toEqual(result.payload?.slack_blocks);
    const el = box.element();
    if (!(el instanceof HTMLElement)) {
      throw new Error("no box");
    }
    // It scrolls by itself and stays within the 360 px frame.
    expect(getComputedStyle(el).overflowX).toBe("auto");
    expect(el.scrollWidth).toBeGreaterThan(el.clientWidth);
    expect(el.getBoundingClientRect().width).toBeLessThanOrEqual(360);
    expect(page.getByTestId("frame").element().scrollWidth).toBeLessThanOrEqual(360);
    await expect.element(box).toHaveAttribute("tabindex", "0");
    await page.getByRole("button", { name: "Hide the payload" }).click();
    expect(page.getByTestId("layout-payload").elements()).toHaveLength(0);
  });

  test("shows the Telegram HTML as text, never as markup", async () => {
    const result = previewResult("html", {
      payload: {
        telegram_html: '<b>#1287</b> <img src=x onerror="alert(1)">',
        telegram_keyboard: [[{ text: "Acknowledge", callback_data: "preview:ack" }]],
      },
    });
    await renderPayload(result, "html");
    await page.getByRole("button", { name: "Show the payload" }).click();
    const box = page.getByTestId("layout-payload");
    await expect.element(box).toMatchTextContent('<b>#1287</b> <img src=x onerror="alert(1)">');
    expect(box.element().querySelector("b, img")).toBeNull();
    await expect.element(box).toMatchTextContent('"inline_keyboard"');
  });

  test("shows the Bridge body with its layout and buttons", async () => {
    const result = previewResult("commonmark", { layout: messageLayout({ number: 7 }) });
    await renderPayload(result, "commonmark", 1280);
    await page.getByRole("button", { name: "Show the payload" }).click();
    const text = page.getByRole("region", { name: "The payload Bridge receives" }).element();
    const shown: unknown = JSON.parse(text.textContent ?? "");
    expect(shown).toMatchObject({
      layout: { number: 7 },
      buttons: [{ label: "Acknowledge" }, { label: "Resolve" }, { label: "Snooze 1h" }],
    });
  });

  test("in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderPayload(previewResult("html"), "html");
    await page.getByRole("button", { name: "Показать содержимое" }).click();
    await expect
      .element(page.getByRole("region", { name: "Содержимое, которое получает Telegram" }))
      .toBeVisible();
    await expect.element(page.getByRole("button", { name: "Скрыть содержимое" })).toBeVisible();
  });
});

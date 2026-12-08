// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The compact layout of a Root message as each messenger lays it out, in a real browser (C-29.FR-4, FR-8, AC-7): the
// title with the status word, the fields, the texts, the key labels with "N values", the Alerts with "…and K more" and
// the resolved ones struck through, the people, the notices and the links in Mattermost, Slack and Telegram form; the
// Bridge's JSON beside the CommonMark body, or the note that a Route with a template of its own has no layout; values
// drawn as text, links opened only when they are http(s); English and Russian. For the editor's preview (C-38.FR-12,
// AC-8): the blocks in the layout's order, Mattermost's fields under the text, what shortening cut left out, the
// buttons of the payload, and the length lines — "Length: 812 / 4,096 (Telegram)", "Blocks: 9 / 50 (Slack)", a
// Bridge's limit or none — with "Shortened: the description and 4 Alerts are cut" in the order of the cut.

import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { MessageLayout, TemplatePreviewResult } from "../api/gen/model";
import i18n from "../i18n";
import {
  type PreviewMarkup,
  messageLayout,
  previewCut,
  previewResult,
} from "../test/fixtures/message-layout";
import {
  BridgeLayoutPreview,
  LayoutLengthLines,
  type LayoutMarkup,
  MessageLayoutPreview,
  keyLabelTexts,
  layoutOrder,
  shortenedText,
  withoutCut,
} from "./message-layout-preview";

/** Waits until an element's text holds a text: toHaveTextContent with a string compares all of it. */
const hasText = (el: { element: () => Element }, text: string) =>
  vi.waitFor(() => expect(el.element().textContent).toContain(text));

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

async function renderLayout(layout: MessageLayout, markup: LayoutMarkup) {
  await render(
    <I18nextProvider i18n={i18n}>
      <MessageLayoutPreview layout={layout} markup={markup} />
    </I18nextProvider>,
  );
}

describe("keyLabelTexts", () => {
  test("shows a label as name=value, and one whose Alerts differ as name: N values", () => {
    const layout = messageLayout({
      labels: [
        { key: "system", value: "kubernetes" },
        { key: "namespace", value: "2 values" },
        { key: "node", value: "5 значений" },
        { key: "env", value: "values" },
      ],
    });
    expect(keyLabelTexts(layout)).toEqual([
      "system=kubernetes",
      "namespace: 2 values",
      "node: 5 значений",
      "env=values",
    ]);
  });
});

describe.each<[LayoutMarkup, string]>([
  ["markdown", "layout-mattermost"],
  ["mrkdwn", "layout-slack"],
  ["html", "layout-telegram"],
])("the layout in %s", (markup, root) => {
  test("shows the title with the status, the fields, the texts, the labels, the Alerts, the people and the links", async () => {
    await renderLayout(messageLayout(), markup);
    const card = page.getByTestId(root);
    await hasText(
      card.getByTestId("layout-title"),
      markup === "markdown"
        ? "#1287 KubernetesContainerOOMKilled (opens in a new tab) — Firing"
        : "#1287 KubernetesContainerOOMKilled — Firing",
    );
    const fields = card.getByTestId("layout-fields");
    for (const text of [
      "Severity",
      "warning",
      "Route",
      "Infrastructure",
      "Teams",
      "payments",
      "Started",
      "03:12",
    ]) {
      await hasText(fields, text);
    }
    await expect.element(card.getByText("Container restarted for lack of memory")).toBeVisible();
    await expect
      .element(card.getByText("A container in checkout went over", { exact: false }))
      .toBeVisible();
    for (const label of ["system=kubernetes", "team=payments", "namespace=checkout"]) {
      await hasText(card.getByTestId("layout-labels"), label);
    }
    await hasText(
      card.getByTestId("layout-alerts"),
      "pod: checkout-api-7d9f4, checkout-api-5b2c1, checkout-worker-8e6a0",
    );
    expect(card.getByTestId("layout-alerts").element().querySelector("s")?.textContent).toBe(
      "checkout-worker-8e6a0",
    );
    await hasText(card, "Assignees: @ivan (devops), @petr (payments)");
    await expect
      .element(page.getByText("The buttons of the Destination are added", { exact: false }))
      .toBeVisible();
  });

  test("lists the Alerts not named as '…and K more', and leaves out what the layout lacks", async () => {
    await renderLayout(
      messageLayout({
        alerts: {
          label: "node",
          values: [{ value: "node-a1", resolved: false }],
          total: 12,
        },
        summary: "",
        description: "",
        labels: [],
        assignees: [],
        notices: ["Storm: 30 new Alert Groups a minute"],
      }),
      markup,
    );
    const card = page.getByTestId(root);
    await hasText(card.getByTestId("layout-alerts"), "node: node-a1 …and 11 more");
    await hasText(card, "Storm: 30 new Alert Groups a minute");
    expect(card.getByTestId("layout-labels").elements()).toHaveLength(0);
    expect(card.getByText("Assignees", { exact: false }).elements()).toHaveLength(0);
  });

  test("shows no Alerts line for one Alert, and no fields when there are none", async () => {
    await renderLayout(messageLayout({ alerts: null, fields: [] }), markup);
    const card = page.getByTestId(root);
    expect(card.getByTestId("layout-alerts").elements()).toHaveLength(0);
    expect(card.getByTestId("layout-fields").elements()).toHaveLength(0);
  });

  test("draws values as text and opens only http(s) links, in a new tab", async () => {
    await renderLayout(
      messageLayout({
        title: "<img src=x onerror=alert(1)>",
        summary: "**not bold** [x](https://evil.example)",
      }),
      markup,
    );
    expect(document.querySelector("img")).toBeNull();
    expect(document.querySelector("strong")).toBeNull();
    await expect.element(page.getByText("**not bold** [x](https://evil.example)")).toBeVisible();
    const open = page.getByRole("link", { name: "Open in Muster (opens in a new tab)" });
    await expect
      .element(open)
      .toHaveAttribute("href", "https://muster.example.org/alert-groups/AG1287");
    await expect.element(open).toHaveAttribute("rel", "noopener noreferrer");
    expect(page.getByRole("link", { name: "Source" }).elements()).toHaveLength(0);
    await hasText(page.getByTestId(root), "Source");
  });
});

describe("the layout of a Mattermost message", () => {
  test("shows the status word of the Route's language and marks the bar by status", async () => {
    await renderLayout(
      messageLayout({ status: { key: "acknowledged", word: "Acknowledged" } }),
      "markdown",
    );
    await hasText(
      page.getByTestId("layout-title"),
      "#1287 KubernetesContainerOOMKilled (opens in a new tab) — Acknowledged",
    );
    expect(page.getByTestId("layout-mattermost").element().className).toContain("border-l-primary");
  });
});

describe("the layout in Russian", () => {
  test("shows the Russian note about the buttons and the words of the layout as given", async () => {
    await i18n.changeLanguage("ru");
    await renderLayout(
      messageLayout({
        status: { key: "firing", word: "Горит" },
        fields: [{ name: "Важность", value: "warning" }],
        alerts: { label: "pod", values: [{ value: "a", resolved: false }], total: 4 },
      }),
      "html",
    );
    await hasText(page.getByTestId("layout-title"), "#1287 KubernetesContainerOOMKilled — Горит");
    await hasText(page.getByTestId("layout-fields"), "Важность: warning");
    await hasText(page.getByTestId("layout-alerts"), "pod: a …и ещё 3");
    await expect
      .element(page.getByText("Назначены: @ivan (devops), @petr (payments)"))
      .toBeVisible();
    await expect
      .element(page.getByText("Кнопки места доставки добавляются при отправке сообщения."))
      .toBeVisible();
  });
});

describe("the Bridge tab", () => {
  test("shows the layout a bridge receives as JSON beside the CommonMark body", async () => {
    const layout = messageLayout({
      owner: { name: "@olga", ref: "u1", team: { name: "payments" } },
    });
    await render(
      <I18nextProvider i18n={i18n}>
        <BridgeLayoutPreview layout={layout} body={"**#1287** KubernetesContainerOOMKilled"} />
      </I18nextProvider>,
    );
    const json = page.getByTestId("layout-json");
    await hasText(json, '"number": 1287');
    await hasText(json, '"title": "KubernetesContainerOOMKilled"');
    await hasText(json, '"key": "firing"');
    await hasText(json, '"ref": "u1"');
    expect(JSON.parse(json.element().textContent ?? "")).toEqual(layout);
    await hasText(page.getByTestId("layout-body"), "**#1287** KubernetesContainerOOMKilled");
  });

  test("a Route with a template of its own has no layout, and says so", async () => {
    await render(
      <I18nextProvider i18n={i18n}>
        <BridgeLayoutPreview layout={null} body="Own body" />
      </I18nextProvider>,
    );
    await hasText(
      page.getByTestId("layout-bridge-none"),
      "A Route with a template of its own sends a bridge the body only, without a layout.",
    );
    expect(page.getByTestId("layout-json").elements()).toHaveLength(0);
    await hasText(page.getByTestId("layout-body"), "Own body");
  });
});

/** The test ids of a card's blocks in the order the page shows them. */
function orderOf(root: string, ids: string[]): string[] {
  const card = page.getByTestId(root).element();
  return Array.from(card.querySelectorAll(ids.map((id) => `[data-testid="${id}"]`).join(",")))
    .map((e) => e.getAttribute("data-testid") ?? "")
    .filter((id, index, all) => all.indexOf(id) === index);
}

describe("the editor's preview of a layout", () => {
  const moved = messageLayout({ order: ["alerts", "fields", "labels", "text"] });

  test("takes the layout's order, else Muster's default", () => {
    expect(layoutOrder(messageLayout())).toEqual(["fields", "text", "labels", "alerts"]);
    expect(layoutOrder(moved)).toEqual(["alerts", "fields", "labels", "text"]);
    expect(layoutOrder(messageLayout({ order: ["labels", "labels", "alerts"] }))).toEqual([
      "labels",
      "alerts",
      "fields",
      "text",
    ]);
  });

  test.each<[LayoutMarkup, string]>([
    ["mrkdwn", "layout-slack"],
    ["html", "layout-telegram"],
  ])("draws the blocks of %s in the layout's order", async (markup, root) => {
    await renderLayout(moved, markup);
    expect(orderOf(root, ["layout-alerts", "layout-fields", "layout-labels"])).toEqual([
      "layout-alerts",
      "layout-fields",
      "layout-labels",
    ]);
  });

  test("draws Mattermost's text in the layout's order and its fields under the text, as Mattermost does", async () => {
    await renderLayout(moved, "markdown");
    expect(
      orderOf("layout-mattermost", [
        "layout-alerts",
        "layout-labels",
        "layout-links",
        "layout-fields",
      ]),
    ).toEqual(["layout-alerts", "layout-labels", "layout-links", "layout-fields"]);
  });

  test("leaves out what shortening cut", async () => {
    const cut = withoutCut(
      messageLayout(),
      previewCut({ blocks: ["description", "alerts"], description: true, alerts: 3 }),
    );
    expect(cut.description).toBe("");
    expect(cut.alerts).toBeNull();
    expect(cut.summary).toBe("Container restarted for lack of memory");
    expect(withoutCut(messageLayout(), previewCut())).toEqual(messageLayout());
    await renderLayout(cut, "html");
    expect(page.getByText("A container in checkout", { exact: false }).elements()).toHaveLength(0);
    expect(page.getByTestId("layout-alerts").elements()).toHaveLength(0);
  });

  test.each<[LayoutMarkup, string[][]]>([
    ["markdown", [["Acknowledge", "Resolve", "Snooze 1h"]]],
    ["mrkdwn", [["Acknowledge", "Resolve", "Snooze 1h"]]],
    ["html", [["Acknowledge", "Resolve"], ["Snooze 1h"]]],
  ])("draws the buttons of the %s payload, which press nothing", async (markup, rows) => {
    await render(
      <I18nextProvider i18n={i18n}>
        <MessageLayoutPreview layout={messageLayout()} markup={markup} buttons={rows} />
      </I18nextProvider>,
    );
    const group = page.getByRole("group", { name: "Buttons of the message" });
    expect(
      group
        .getByTestId("layout-button-row")
        .elements()
        .map((row) =>
          Array.from(row.querySelectorAll('[data-testid="layout-button"]'), (b) => b.textContent),
        ),
    ).toEqual(rows);
    expect(group.getByRole("button").elements()).toHaveLength(0);
    expect(
      page.getByText("The buttons of the Destination are added", { exact: false }).elements(),
    ).toHaveLength(0);
  });
});

async function renderLines(result: TemplatePreviewResult, markup: PreviewMarkup) {
  await render(
    <I18nextProvider i18n={i18n}>
      <LayoutLengthLines result={result} markup={markup} />
    </I18nextProvider>,
  );
}

describe("the length lines", () => {
  test.each<[PreviewMarkup, Partial<TemplatePreviewResult>, string]>([
    ["html", {}, "Length: 812 / 4,096 (Telegram)"],
    ["markdown", { length: 4512 }, "Length: 4,512 / 16,383 (Mattermost)"],
    ["mrkdwn", {}, "Length: 412 / 3,000 (Slack)"],
    ["commonmark", { messenger_limit: 1000 }, "Length: 812 / 1,000 (Bridge)"],
    ["commonmark", {}, "Length: 812 (Bridge), no limit"],
  ])("show the %s length against its limit", async (markup, overrides, text) => {
    await renderLines(previewResult(markup, overrides), markup);
    await expect.element(page.getByTestId("layout-length")).toHaveTextContent(text);
    expect(page.getByTestId("layout-length").element().className).toContain(
      "text-muted-foreground",
    );
    expect(page.getByTestId("layout-shortened").elements()).toHaveLength(0);
  });

  test("Slack also counts its blocks against 50", async () => {
    await renderLines(previewResult("mrkdwn"), "mrkdwn");
    await expect
      .element(page.getByTestId("layout-blocks-count"))
      .toHaveTextContent("Blocks: 9 / 50 (Slack)");
  });

  test("the other messengers have no block count", async () => {
    await renderLines(previewResult("html", { slack_block_count: 9 }), "html");
    expect(page.getByTestId("layout-blocks-count").elements()).toHaveLength(0);
  });

  test("a message over its limit is red and says what shortening cut, the description first", async () => {
    await renderLines(
      previewResult("html", {
        length: 5210,
        cut: previewCut({ blocks: ["description", "alerts"], description: true, alerts: 4 }),
      }),
      "html",
    );
    const length = page.getByTestId("layout-length");
    await expect.element(length).toHaveTextContent("Length: 5,210 / 4,096 (Telegram)");
    expect(length.element().className).toContain("text-destructive");
    await expect
      .element(page.getByTestId("layout-shortened"))
      .toHaveTextContent("Shortened: the description and 4 Alerts are cut");
  });

  test("with the description hidden the Alert list is cut first", async () => {
    await renderLines(
      previewResult("mrkdwn", {
        slack_block_count: 51,
        cut: previewCut({ blocks: ["alerts"], alerts: 4 }),
      }),
      "mrkdwn",
    );
    expect(page.getByTestId("layout-blocks-count").element().className).toContain(
      "text-destructive",
    );
    await expect
      .element(page.getByTestId("layout-shortened"))
      .toHaveTextContent("Shortened: 4 Alerts are cut");
  });

  test("in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderLines(
      previewResult("html", {
        cut: previewCut({ blocks: ["description", "alerts"], description: true, alerts: 5 }),
      }),
      "html",
    );
    await expect
      .element(page.getByTestId("layout-length"))
      .toMatchTextContent(/^Длина: 812 \/ 4\s096 \(Telegram\)$/u);
    await expect
      .element(page.getByTestId("layout-shortened"))
      .toHaveTextContent("Сокращено: отрезано описание и 5 алертов");
  });
});

const text = (blocks: TemplatePreviewResult["cut"], locale = "en") =>
  shortenedText(i18n.t, blocks, locale);

describe("shortenedText", () => {
  test("names the cut blocks in their order and agrees with them", () => {
    expect(text(previewCut())).toBeNull();
    expect(text(null)).toBeNull();
    expect(text(previewCut({ blocks: ["description"], description: true }))).toBe(
      "Shortened: the description is cut",
    );
    expect(text(previewCut({ blocks: ["alerts"], alerts: 1 }))).toBe("Shortened: 1 Alert is cut");
    expect(text(previewCut({ blocks: ["alerts", "summary"], summary: true, alerts: 1 }))).toBe(
      "Shortened: 1 Alert and the summary are cut",
    );
    expect(
      text(
        previewCut({
          blocks: ["description", "alerts", "summary", "labels"],
          description: true,
          summary: true,
          labels: true,
          alerts: 12,
        }),
      ),
    ).toBe("Shortened: the description, 12 Alerts, the summary, and the key labels are cut");
    expect(text(previewCut({ blocks: ["labels"], labels: true }))).toBe(
      "Shortened: the key labels are cut",
    );
    expect(text(previewCut({ blocks: ["body"] }))).toBe(
      "Shortened: the end of the template's text is cut",
    );
  });

  test("in Russian, with Russian plurals", async () => {
    await i18n.changeLanguage("ru");
    expect(text(previewCut({ blocks: ["description"], description: true }), "ru")).toBe(
      "Сокращено: отрезано описание",
    );
    expect(
      text(previewCut({ blocks: ["description", "alerts"], description: true, alerts: 4 }), "ru"),
    ).toBe("Сокращено: отрезано описание и 4 алерта");
    expect(text(previewCut({ blocks: ["alerts"], alerts: 21 }), "ru")).toBe(
      "Сокращено: отрезан 21 алерт",
    );
    // A compound subject takes the plural.
    expect(
      text(previewCut({ blocks: ["alerts", "summary"], summary: true, alerts: 1 }), "ru"),
    ).toBe("Сокращено: отрезаны 1 алерт и краткое описание");
    expect(
      text(previewCut({ blocks: ["alerts", "summary"], summary: true, alerts: 5 }), "ru"),
    ).toBe("Сокращено: отрезано 5 алертов и краткое описание");
    expect(text(previewCut({ blocks: ["labels"], labels: true }), "ru")).toBe(
      "Сокращено: отрезаны ключевые метки",
    );
    expect(text(previewCut({ blocks: ["body"] }), "ru")).toBe(
      "Сокращено: отрезано окончание текста шаблона",
    );
  });
});

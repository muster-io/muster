// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Blocks from top to bottom" in a real browser (C-38.FR-2, C-38.AC-10): the fixed title, the four movable blocks with
// a switch, a handle and "Move up" and "Move down", and the fixed blocks with "Open in Muster" and the switch "Other
// links"; "Move up" from the keyboard moves the Alert list above Key labels, then above Text, keeps the focus on the
// button and announces the place; a drag by the handle moves a block; the switches hide a block, the summary or the
// description and the other links; read-only, the same blocks with no switch, handle or button — in English and
// Russian.

import { useEffect, useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { type LayoutDraft, draftOf } from "../lib/message-layout";
import { routeMessageLayout } from "../test/fixtures/message-layout";
import { MessageLayoutBlocks } from "./message-layout-blocks";

let latest: LayoutDraft;

/** Keeps the draft the blocks hold last, for the assertions. */
function remember(draft: LayoutDraft): void {
  latest = draft;
}

function Harness({ readOnly = false }: { readOnly?: boolean }) {
  const [draft, setDraft] = useState(() => draftOf(routeMessageLayout()));
  useEffect(() => remember(draft), [draft]);
  return (
    <MessageLayoutBlocks
      id="blocks"
      draft={draft}
      readOnly={readOnly}
      onChange={readOnly ? undefined : setDraft}
      slots={{
        fields: <p data-testid="slot-fields">chips</p>,
        labels: <p data-testid="slot-labels">labels</p>,
        alerts: <p data-testid="slot-alerts">values</p>,
      }}
    />
  );
}

async function renderBlocks(readOnly = false) {
  await render(
    <I18nextProvider i18n={i18n}>
      <Harness readOnly={readOnly} />
    </I18nextProvider>,
  );
  await expect.element(page.getByTestId("layout-blocks")).toBeVisible();
}

const blockNames = () =>
  page
    .getByTestId("layout-block")
    .elements()
    .map((e) => e.getAttribute("data-block"));
const row = (name: string) =>
  page.getByRole("listitem").filter({ has: page.getByRole("heading", { name, exact: true }) });

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("the blocks", () => {
  test("lists the fixed title, the four movable blocks with a switch and a handle, and the fixed blocks", async () => {
    await renderBlocks();
    const section = page.getByTestId("layout-blocks");
    await expect
      .element(section.getByRole("heading", { name: "Blocks from top to bottom", level: 2 }))
      .toBeVisible();
    const headings = section
      .getByRole("heading", { level: 3 })
      .elements()
      .map((e) => e.textContent);
    expect(headings).toEqual([
      "#N title and the status as a word",
      "Fields",
      "Text",
      "Key labels",
      "Alert list",
      "Notices",
      "Assignees / Acknowledged by",
      "Buttons — the set of each Destination",
      "Links",
    ]);
    expect(blockNames()).toEqual(["fields", "text", "labels", "alerts"]);
    for (const name of ["Fields", "Text", "Key labels", "Alert list"]) {
      const r = row(name);
      await expect.element(r.getByRole("switch", { name, exact: true })).toBeChecked();
      await expect.element(r.getByTestId("layout-block-handle")).toBeInTheDocument();
      await expect.element(r.getByRole("button", { name: "Move up", exact: true })).toBeVisible();
      await expect.element(r.getByRole("button", { name: "Move down", exact: true })).toBeVisible();
    }
    // The fixed blocks are text, with no switch but "Other links".
    const fixed = page.getByTestId("layout-fixed-block");
    expect(fixed.elements()).toHaveLength(5);
    for (const f of fixed.elements()) {
      expect(f.textContent).toContain("always shown");
    }
    await expect
      .element(row("Links").getByText("Open in Muster — always shown", { exact: true }))
      .toBeVisible();
    await expect.element(row("Links").getByRole("switch", { name: "Other links" })).toBeChecked();
    expect(row("Notices").getByRole("switch").elements()).toHaveLength(0);
    await expect.element(page.getByTestId("slot-fields")).toBeVisible();
    await expect.element(row("Text").getByRole("switch", { name: "Summary" })).toBeChecked();
    await expect.element(row("Text").getByRole("switch", { name: "Description" })).toBeChecked();
  });

  test("'Move up' from the keyboard moves the Alert list above Key labels, then above Text, and announces it", async () => {
    await renderBlocks();
    const up = row("Alert list").getByRole("button", { name: "Move up", exact: true });
    const el = up.element();
    if (el instanceof HTMLElement) {
      el.focus();
    }
    await userEvent.keyboard("{Enter}");
    expect(blockNames()).toEqual(["fields", "text", "alerts", "labels"]);
    await expect
      .element(page.getByRole("status"))
      .toHaveTextContent("Alert list moved to position 3 of 4.");
    // The focus stays on "Move up" of the Alert list, which pressed again moves it above Text.
    await expect.poll(() => document.activeElement?.getAttribute("data-move")).toBe("alerts-up");
    await userEvent.keyboard(" ");
    expect(blockNames()).toEqual(["fields", "alerts", "text", "labels"]);
    expect(latest.order).toEqual(["fields", "alerts", "text", "labels"]);
    await expect
      .element(page.getByRole("status"))
      .toHaveTextContent("Alert list moved to position 2 of 4.");
    // The first block cannot move up, the last one not down.
    const fieldsUp = row("Fields").getByRole("button", { name: "Move up", exact: true });
    await expect.element(fieldsUp).toHaveAttribute("aria-disabled", "true");
    // It stays in the tab order, and pressing it does nothing.
    const top = fieldsUp.element();
    if (top instanceof HTMLElement) {
      top.focus();
    }
    await userEvent.keyboard("{Enter}");
    expect(blockNames()).toEqual(["fields", "alerts", "text", "labels"]);
    const labelsDown = row("Key labels").getByRole("button", { name: "Move down", exact: true });
    await expect.element(labelsDown).toHaveAttribute("aria-disabled", "true");
    await row("Text").getByRole("button", { name: "Move down", exact: true }).click();
    expect(blockNames()).toEqual(["fields", "alerts", "labels", "text"]);
  });

  test("the drag handle moves a block above another", async () => {
    await renderBlocks();
    await userEvent.dragAndDrop(
      row("Alert list").getByTestId("layout-block-handle"),
      row("Text").getByRole("heading", { name: "Text" }),
      { targetPosition: { x: 4, y: 2 } },
    );
    await expect.poll(blockNames).toEqual(["fields", "alerts", "text", "labels"]);
    expect(latest.order).toEqual(["fields", "alerts", "text", "labels"]);
  });

  test("the switches hide a block, the description and the other links; a hidden block keeps its place", async () => {
    await renderBlocks();
    await row("Text").getByRole("switch", { name: "Description" }).click();
    expect(latest.showDescription).toBe(false);
    await row("Links").getByRole("switch", { name: "Other links" }).click();
    expect(latest.showLinks).toBe(false);
    await row("Fields").getByRole("switch", { name: "Fields", exact: true }).click();
    expect(latest.shown.fields).toBe(false);
    await expect.element(page.getByTestId("slot-fields")).not.toBeInTheDocument();
    expect(blockNames()).toEqual(["fields", "text", "labels", "alerts"]);
    await row("Fields").getByRole("switch", { name: "Fields", exact: true }).click();
    await expect.element(page.getByTestId("slot-fields")).toBeVisible();
    await row("Alert list").getByRole("switch", { name: "Alert list" }).click();
    expect(latest.shown.alerts).toBe(false);
    await expect.element(page.getByTestId("slot-alerts")).not.toBeInTheDocument();
    await expect
      .element(page.getByTestId("layout-block").nth(3))
      .toHaveAttribute("data-shown", "false");
  });
});

describe("read-only", () => {
  test.each([
    {
      language: "en",
      names: ["Fields", "Text", "Key labels", "Alert list"],
      shown: "shown",
      links: "Other links: shown",
    },
    {
      language: "ru",
      names: ["Поля", "Текст", "Ключевые метки", "Список алертов"],
      shown: "показывается",
      links: "Прочие ссылки: показывается",
    },
  ])(
    "the same blocks with no switch, handle or button in $language",
    async ({ language, names, shown, links }) => {
      await i18n.changeLanguage(language);
      await renderBlocks(true);
      expect(blockNames()).toEqual(["fields", "text", "labels", "alerts"]);
      for (const name of names) {
        await expect.element(row(name).getByTestId("layout-block-state")).toHaveTextContent(shown);
      }
      expect(page.getByRole("switch").elements()).toHaveLength(0);
      expect(page.getByRole("button").elements()).toHaveLength(0);
      expect(page.getByTestId("layout-block-handle").elements()).toHaveLength(0);
      await expect.element(page.getByText(links, { exact: true })).toBeVisible();
    },
  );
});

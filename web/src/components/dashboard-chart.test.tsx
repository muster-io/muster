// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Volume and times per day" in a real browser (C-40.FR-5, FR-11, C-40.AC-1, AC-8): a row for every day of the period,
// each bar split into the critical Alert Groups and those below critical, with the medians of the day beside it, drawn
// as SVG sized by attributes, with no style attribute and no style element, in a table that is its text alternative;
// a period of one day goes by hour; a period without Alert Groups says so; the chart scrolls inside its own region at
// 360 CSS pixels; and the Russian plurals of its summary.

import { afterEach, beforeEach, describe, expect, test } from "vitest";
import { page } from "vitest/browser";

import i18n from "../i18n";
import {
  acceptanceItem,
  selectionItem,
  selectionRead,
  statisticsDay,
  statisticsHour,
} from "../test/fixtures/dashboard";
import { renderWithApp } from "../test/fixtures/escalation-chains";
// The layout is by classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { VolumeChart, barParts } from "./dashboard-chart";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  await i18n.changeLanguage("en");
  await page.viewport(1280, 800);
});

const rows = () => page.getByTestId("dashboard-chart-row");

describe("barParts", () => {
  test("splits a bar as long as its count into critical and below critical", () => {
    expect(barParts(3, 2, 3)).toEqual({ critical: 67, below: 33 });
    expect(barParts(2, 0, 3)).toEqual({ critical: 0, below: 67 });
    expect(barParts(0, 0, 3)).toEqual({ critical: 0, below: 0 });
    // A part with Alert Groups always shows, however small.
    expect(barParts(100, 1, 100)).toEqual({ critical: 1, below: 99 });
    expect(barParts(100, 99, 100)).toEqual({ critical: 99, below: 1 });
  });
});

describe("VolumeChart", () => {
  test("a row for every day, each bar split into critical and below critical, drawn by attributes only", async () => {
    const { container } = await renderWithApp(
      <VolumeChart statistics={selectionRead(acceptanceItem())} timeZone="Europe/Berlin" />,
      ["alert-groups:read"],
    );
    await expect
      .element(page.getByTestId("dashboard-chart-summary"))
      .toHaveTextContent("5 Alert Groups: 2 critical, 3 below critical");
    // 24 November to 1 December in Berlin, the days without Alert Groups too.
    await expect.element(rows()).toHaveLength(8);
    const table = page.getByRole("table", { name: "Alert Groups per day of start" });
    await expect.element(table).toBeVisible();
    for (const header of [
      "Day",
      "Alert Groups",
      "Critical",
      "Below critical",
      "Median time to acknowledge",
      "Median time to resolve",
    ]) {
      await expect.element(table.getByRole("columnheader", { name: header })).toBeVisible();
    }

    const busy = rows().nth(3);
    await expect.element(busy.getByRole("rowheader")).toHaveTextContent("Nov 27, 2026");
    await expect.element(busy.getByTestId("chart-total")).toHaveTextContent("3");
    await expect.element(busy.getByTestId("chart-critical")).toHaveTextContent("2");
    await expect.element(busy.getByTestId("chart-below")).toHaveTextContent("1");
    await expect.element(busy.getByTestId("chart-ack")).toHaveTextContent("3 min");
    await expect.element(busy.getByTestId("chart-resolve")).toHaveTextContent("15 min");
    expect(busy.getByTestId("bar-critical").element().getAttribute("width")).toBe("67");
    expect(busy.getByTestId("bar-below").element().getAttribute("x")).toBe("67");
    expect(busy.getByTestId("bar-below").element().getAttribute("width")).toBe("33");

    const last = rows().nth(7);
    await expect.element(last.getByTestId("chart-total")).toHaveTextContent("2");
    expect(last.getByTestId("bar-critical").element().getAttribute("width")).toBe("0");
    expect(last.getByTestId("bar-below").element().getAttribute("width")).toBe("67");

    const quiet = rows().nth(0);
    await expect.element(quiet.getByTestId("chart-total")).toHaveTextContent("0");
    await expect.element(quiet.getByTestId("chart-ack")).toHaveTextContent("—");
    await expect.element(quiet.getByTestId("chart-resolve")).toHaveTextContent("—");

    // The Content Security Policy allows no inline style: the chart has no style attribute and no style element.
    expect(container.querySelectorAll("[style]")).toHaveLength(0);
    expect(container.querySelectorAll("style")).toHaveLength(0);
    for (const svg of container.querySelectorAll("svg")) {
      expect(svg.getAttribute("aria-hidden")).toBe("true");
    }
  });

  test("a period of one day goes by hour", async () => {
    const item = selectionItem({
      alert_group_count: 2,
      per_day: [],
      per_hour: [
        statisticsHour("2026-11-30T08:00:00Z", { alert_group_count: 1, critical_count: 1 }),
        statisticsHour("2026-11-30T13:00:00Z", { alert_group_count: 1 }),
      ],
    });
    await renderWithApp(
      <VolumeChart
        statistics={selectionRead(item, {
          from: "2026-11-29T23:00:00Z",
          to: "2026-11-30T23:00:00Z",
        })}
        timeZone="Europe/Berlin"
      />,
      ["alert-groups:read"],
    );
    const table = page.getByRole("table", { name: "Alert Groups per hour of start" });
    await expect.element(table.getByRole("columnheader", { name: "Hour" })).toBeVisible();
    await expect.element(rows()).toHaveLength(24);
    await expect.element(rows().nth(0).getByRole("rowheader")).toHaveTextContent("00:00");
    await expect.element(rows().nth(9).getByRole("rowheader")).toHaveTextContent("09:00");
    await expect.element(rows().nth(9).getByTestId("chart-critical")).toHaveTextContent("1");
    await expect.element(rows().nth(14).getByTestId("chart-below")).toHaveTextContent("1");
  });

  test("a period without Alert Groups says so", async () => {
    await renderWithApp(
      <VolumeChart statistics={selectionRead(selectionItem())} timeZone="Europe/Berlin" />,
      ["alert-groups:read"],
    );
    await expect
      .element(page.getByTestId("dashboard-chart-empty"))
      .toHaveTextContent("No Alert Groups started in this period.");
    expect(rows().elements()).toHaveLength(0);
  });

  test("scrolls inside its own region at 360 CSS pixels", async () => {
    await page.viewport(360, 740);
    await renderWithApp(
      <div className="w-full min-w-0">
        <VolumeChart statistics={selectionRead(acceptanceItem())} timeZone="Europe/Berlin" />
      </div>,
      ["alert-groups:read"],
    );
    const region = page.getByRole("region", { name: "Alert Groups per day of start" });
    await expect.element(region).toBeVisible();
    const el = region.element();
    expect(el.scrollWidth).toBeGreaterThan(el.clientWidth);
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
      document.documentElement.clientWidth,
    );
  });

  test("the summary takes the Russian plurals", async () => {
    await i18n.changeLanguage("ru");
    await renderWithApp(
      <VolumeChart statistics={selectionRead(acceptanceItem())} timeZone="Europe/Berlin" />,
      ["alert-groups:read"],
    );
    await expect
      .element(page.getByTestId("dashboard-chart-summary"))
      .toHaveTextContent("5 групп алертов: 2 критические, 3 ниже критического");
    await expect
      .element(page.getByRole("table", { name: "Группы алертов по дням начала" }))
      .toBeVisible();
  });

  test("one critical Alert Group in Russian", async () => {
    await i18n.changeLanguage("ru");
    const item = selectionItem({
      alert_group_count: 1,
      per_day: [statisticsDay("2026-11-30", { alert_group_count: 1, critical_count: 1 })],
    });
    await renderWithApp(<VolumeChart statistics={selectionRead(item)} timeZone="Europe/Berlin" />, [
      "alert-groups:read",
    ]);
    await expect
      .element(page.getByTestId("dashboard-chart-summary"))
      .toHaveTextContent("1 группа алертов: 1 критическая, 0 ниже критического");
  });
});

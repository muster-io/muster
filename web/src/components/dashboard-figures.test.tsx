// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The figures of the dashboard in a real browser, against a stubbed API (C-40.FR-4, FR-9, C-40.AC-1, AC-3, AC-7): with
// the data of C-40.AC-1 they read 5 Alert Groups with "+150 %" against the previous 7 days, a median time to
// acknowledge of 4 minutes and to resolve of 30 minutes with their 95th percentiles; a change is in the same neutral
// colour whether it rises or falls; a previous period without Alert Groups shows no change; a period without Alert
// Groups says so and its times read "—", never 0 minutes; "Open now" reads the counts twice, once with unclaimed=true,
// with the filters but no period and not "Acknowledged first by", and links each number to the list; and in Russian.

import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";

import type { AlertGroupStatisticsItem } from "../api/gen/model";
import i18n from "../i18n";
import { periodStatisticsQuery } from "../lib/dashboard";
import type { PeriodFilterSearch } from "../lib/statistics-search";
import {
  PREVIOUS,
  acceptanceItem,
  acceptancePrevious,
  counts,
  selectionItem,
  selectionRead,
} from "../test/fixtures/dashboard";
import { renderWithApp } from "../test/fixtures/escalation-chains";
import { reply } from "../test/fixtures/schedules";
// The colours are by classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { AlertGroupsFigure, OpenNowFigure, TimeFigure } from "./dashboard-figures";

let current: AlertGroupStatisticsItem;
let previous: AlertGroupStatisticsItem;
let requests: URL[] = [];

beforeEach(async () => {
  current = acceptanceItem();
  previous = acceptancePrevious();
  requests = [];
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    requests.push(url);
    switch (url.pathname) {
      case "/api/v1/alert-group-statistics":
        return Promise.resolve(
          reply(
            200,
            url.searchParams.has("to") ? selectionRead(previous, PREVIOUS) : selectionRead(current),
          ),
        );
      case "/api/v1/alert-group-counts":
        return Promise.resolve(
          reply(
            200,
            url.searchParams.get("unclaimed") === "true"
              ? counts({ firing: 1, all: 1 })
              : counts({ firing: 3, acknowledged: 2, snoozed: 1, resolved: 9, all: 15 }),
          ),
        );
      default:
        return Promise.resolve(reply(404, {}));
    }
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

function Figures({ search }: { search: PeriodFilterSearch }) {
  const query = periodStatisticsQuery(
    { group_by: "all", time_zone: "Europe/Berlin" },
    search,
    "UTC",
  );
  return (
    <div>
      <AlertGroupsFigure query={query} search={search} />
      <TimeFigure kind="acknowledge" query={query} search={search} />
      <TimeFigure kind="resolve" query={query} search={search} />
      <OpenNowFigure search={search} />
    </div>
  );
}

const figure = (name: string) => page.getByTestId(`figure-${name}`);
const colour = (el: Element) => getComputedStyle(el).color;

describe("the figures", () => {
  test("read 5 Alert Groups, +150 %, 4 minutes and 30 minutes with the data of C-40.AC-1", async () => {
    await renderWithApp(<Figures search={{}} />, ["alert-groups:read"]);
    const groups = figure("alert-groups");
    await expect.element(groups.getByRole("heading", { name: "Alert Groups" })).toBeVisible();
    await expect.element(groups.getByText("Started in the period.")).toBeVisible();
    await expect.element(groups.getByTestId("figure-value")).toHaveTextContent("5");
    await expect
      .element(groups.getByTestId("figure-change"))
      .toHaveTextContent("+150 % vs the previous 7 days");

    const ack = figure("time-to-acknowledge");
    await expect.element(ack.getByRole("heading", { name: "Time to acknowledge" })).toBeVisible();
    await expect.element(ack.getByTestId("figure-value")).toHaveTextContent("4 min");
    await expect.element(ack.getByText("median", { exact: true })).toBeVisible();
    await expect.element(ack.getByText("95th percentile")).toBeVisible();
    await expect.element(ack.getByTestId("figure-p95")).toHaveTextContent("6 min");
    // The previous period has nothing acknowledged: no change.
    expect(ack.getByTestId("figure-change").elements()).toHaveLength(0);

    const resolve = figure("time-to-resolve");
    await expect.element(resolve.getByRole("heading", { name: "Time to resolve" })).toBeVisible();
    await expect.element(resolve.getByTestId("figure-value")).toHaveTextContent("30 min");
    await expect.element(resolve.getByTestId("figure-p95")).toHaveTextContent("57 min");

    // The period, then the 7 days just before the bounds the server answered with.
    const statistics = requests.filter((u) => u.pathname === "/api/v1/alert-group-statistics");
    expect(statistics).toHaveLength(2);
    expect(statistics[0]?.searchParams.get("group_by")).toBe("all");
    expect(statistics[0]?.searchParams.has("from")).toBe(false);
    expect(statistics[1]?.searchParams.get("from")).toBe("2026-11-17T12:00:00.000Z");
    expect(statistics[1]?.searchParams.get("to")).toBe("2026-11-24T12:00:00Z");
  });

  test("a change of a time, and a fall, are shown in the same neutral colour as a rise", async () => {
    previous = selectionItem({
      alert_group_count: 10,
      time_to_acknowledge: { count: 4, median_seconds: 360, p95_seconds: 400 },
      time_to_resolve: { count: 4, median_seconds: 1500, p95_seconds: 1600 },
    });
    await renderWithApp(<Figures search={{ period: "30d" }} />, ["alert-groups:read"]);
    const fall = figure("alert-groups").getByTestId("figure-change-value");
    await expect.element(fall).toHaveTextContent("−50 %");
    await expect
      .element(figure("alert-groups").getByTestId("figure-change"))
      .toHaveTextContent("−50 % vs the previous 30 days");
    const faster = figure("time-to-acknowledge").getByTestId("figure-change-value");
    await expect.element(faster).toHaveTextContent("−2 min");
    const slower = figure("time-to-resolve").getByTestId("figure-change-value");
    await expect.element(slower).toHaveTextContent("+5 min");

    const neutral = colour(figure("alert-groups").getByTestId("figure-value").element());
    for (const change of [fall, faster, slower]) {
      expect(colour(change.element())).toBe(neutral);
      expect(change.element().className).not.toMatch(/destructive|success|warning|green|red/);
    }
  });

  test("a previous period without Alert Groups shows no change", async () => {
    previous = selectionItem();
    await renderWithApp(<Figures search={{}} />, ["alert-groups:read"]);
    await expect.element(figure("alert-groups").getByTestId("figure-value")).toHaveTextContent("5");
    for (const name of ["alert-groups", "time-to-acknowledge", "time-to-resolve"]) {
      expect(figure(name).getByTestId("figure-change").elements()).toHaveLength(0);
    }
  });

  test("a period without Alert Groups says so, and its times read —, never 0 minutes", async () => {
    current = selectionItem({
      time_to_acknowledge: { count: 0, median_seconds: 0, p95_seconds: 0 },
    });
    previous = selectionItem();
    await renderWithApp(<Figures search={{}} />, ["alert-groups:read"]);
    await expect.element(figure("alert-groups").getByTestId("figure-value")).toHaveTextContent("0");
    await expect
      .element(figure("alert-groups").getByTestId("dashboard-empty"))
      .toHaveTextContent("No Alert Groups started in this period.");
    for (const name of ["time-to-acknowledge", "time-to-resolve"]) {
      await expect.element(figure(name).getByTestId("figure-value")).toHaveTextContent("—");
      await expect.element(figure(name).getByTestId("figure-p95")).toHaveTextContent("—");
    }
    expect(document.body.textContent).not.toContain("0 min");
  });
});

describe("Open now", () => {
  test("reads the counts twice with the filters, no period and not Acknowledged first by, and links each number", async () => {
    const search: PeriodFilterSearch = {
      period: "30d",
      team: "TM0000000000PA",
      label: ['namespace="payments"'],
      first_acknowledged_by: "me",
    };
    await renderWithApp(<Figures search={search} />, ["alert-groups:read"]);
    const open = figure("open-now");
    await expect.element(open.getByRole("heading", { name: "Open now" })).toBeVisible();
    await expect
      .element(open.getByText("Open Alert Groups that match the filters now, whatever the period."))
      .toBeVisible();
    const number = (kind: string) => open.getByTestId(`open-now-${kind}`);
    await expect.element(number("firing")).toHaveTextContent("3Firing");
    await expect.element(number("acknowledged")).toHaveTextContent("2Acknowledged");
    await expect.element(number("snoozed")).toHaveTextContent("1Snoozed");
    await expect.element(number("unclaimed")).toHaveTextContent("1Unclaimed");

    const countReads = requests.filter((u) => u.pathname === "/api/v1/alert-group-counts");
    expect(countReads).toHaveLength(2);
    expect(countReads.map((u) => u.searchParams.get("unclaimed") ?? "-").toSorted()).toEqual([
      "-",
      "true",
    ]);
    for (const u of countReads) {
      expect(u.searchParams.get("team")).toBe("TM0000000000PA");
      expect(u.searchParams.get("label")).toBe('namespace="payments"');
      for (const absent of ["from", "to", "first_acknowledged_by", "period"]) {
        expect(u.searchParams.has(absent)).toBe(false);
      }
    }

    const href = (kind: string) => {
      const link = number(kind).element().getAttribute("href") ?? "";
      return new URL(link, window.location.origin);
    };
    expect(href("firing").pathname).toBe("/alert-groups");
    expect(href("firing").searchParams.get("tab")).toBe("firing");
    expect(href("acknowledged").searchParams.get("tab")).toBe("acknowledged");
    expect(href("snoozed").searchParams.get("tab")).toBe("snoozed");
    expect(href("unclaimed").searchParams.get("unclaimed")).toBe("true");
    expect(href("unclaimed").searchParams.has("tab")).toBe(false);
    for (const kind of ["firing", "acknowledged", "snoozed", "unclaimed"]) {
      const link = href(kind);
      expect(link.searchParams.get("team")).toBe("TM0000000000PA");
      expect(link.searchParams.has("label")).toBe(true);
      for (const absent of ["first_acknowledged_by", "period", "from", "to"]) {
        expect(link.searchParams.has(absent)).toBe(false);
      }
    }
  });
});

describe("in Russian", () => {
  test("the figures and Open now use the Russian texts", async () => {
    await i18n.changeLanguage("ru");
    await renderWithApp(<Figures search={{}} />, ["alert-groups:read"]);
    await expect
      .element(figure("alert-groups").getByRole("heading", { name: "Группы алертов" }))
      .toBeVisible();
    await expect
      .element(figure("alert-groups").getByTestId("figure-change"))
      .toHaveTextContent("+150 % к предыдущим 7 дням");
    await expect
      .element(
        figure("time-to-acknowledge").getByRole("heading", { name: "Время до подтверждения" }),
      )
      .toBeVisible();
    await expect
      .element(figure("time-to-resolve").getByRole("heading", { name: "Время до закрытия" }))
      .toBeVisible();
    await expect
      .element(figure("time-to-acknowledge").getByText("медиана", { exact: true }))
      .toBeVisible();
    await expect.element(figure("time-to-resolve").getByText("95-й перцентиль")).toBeVisible();
    await expect
      .element(figure("time-to-resolve").getByText("От начала до закрытия, по закрытым группам."))
      .toBeVisible();
    await expect
      .element(figure("time-to-resolve").getByTestId("figure-value"))
      .toHaveTextContent("30 мин");
    await expect
      .element(figure("open-now").getByRole("heading", { name: "Открыто сейчас" }))
      .toBeVisible();
    await expect.element(page.getByTestId("open-now-firing")).toHaveTextContent("3Горят");
  });
});

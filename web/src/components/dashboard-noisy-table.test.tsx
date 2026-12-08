// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Noisy alerts" in a real browser, against a stubbed API (C-40.FR-7, FR-8, FR-9, C-40.AC-5, AC-7): with the data of
// C-40.AC-5 KubePodCrashLooping comes first with 3, 2 and 2, then NodeDown before DiskFull, each with its Routes and
// "—" for a title with nothing resolved; a title links to the Alert Group list searched by it with the dashboard's
// filters, without "Acknowledged first by", on every tab and over the period the server answered; the hint says what the
// search also matches; no title with more than one Alert Group says so; a read that answers 500 shows its error and
// "Try again"; and the Russian texts with their plurals.

import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";

import i18n from "../i18n";
import { titleStatisticsQuery } from "../lib/dashboard";
import type { PeriodFilterSearch } from "../lib/statistics-search";
import { PERIOD, acceptanceTitles, titleRead } from "../test/fixtures/dashboard";
import { renderWithApp } from "../test/fixtures/escalation-chains";
import { hasText, reply } from "../test/fixtures/schedules";
// The layout is by classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { DashboardNoisyTable } from "./dashboard-noisy-table";

const SEARCH: PeriodFilterSearch = {
  period: "30d",
  team: "TM0000000000PA",
  label: ['scope="dash"'],
  first_acknowledged_by: "me",
};

let answer: () => Response;
let requests: URL[] = [];

beforeEach(async () => {
  answer = () => reply(200, titleRead(acceptanceTitles()));
  requests = [];
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    requests.push(url);
    return Promise.resolve(
      url.pathname === "/api/v1/alert-title-statistics" ? answer() : reply(404, {}),
    );
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
  await page.viewport(1280, 800);
});

function Table({ search = SEARCH }: { search?: PeriodFilterSearch }) {
  const query = titleStatisticsQuery({
    team: search.team,
    label: search.label,
    first_acknowledged_by: search.first_acknowledged_by,
    time_zone: "Europe/Berlin",
  });
  return <DashboardNoisyTable query={query} search={search} />;
}

const part = () => page.getByTestId("dashboard-noisy-part");
const rows = () => part().getByTestId("noisy-row");
const cells = (testId: string) =>
  part()
    .getByTestId(testId)
    .elements()
    .map((el) => el.textContent);

describe("Noisy alerts", () => {
  test("lists the titles of C-40.AC-5 in the server's order, with their numbers and Routes", async () => {
    await renderWithApp(<Table />, ["alert-groups:read"]);
    await expect.element(part().getByRole("heading", { name: "Noisy alerts" })).toBeVisible();
    const table = part().getByRole("table", { name: "Noisy alerts: 3 titles" });
    await expect.element(table).toBeVisible();
    expect(
      table
        .getByRole("columnheader")
        .elements()
        .map((el) => el.textContent),
    ).toEqual([
      "Title",
      "Alert Groups",
      "Reopens",
      "Never acknowledged",
      "Median time to resolve",
      "Routes",
    ]);
    expect(cells("noisy-title")).toEqual(["KubePodCrashLooping", "NodeDown", "DiskFull"]);
    expect(cells("noisy-count")).toEqual(["3", "2", "2"]);
    expect(cells("noisy-reopens")).toEqual(["2", "1", "0"]);
    expect(cells("noisy-never-acknowledged")).toEqual(["2", "0", "0"]);
    expect(cells("noisy-resolve")).toEqual(["2 min", "—", "—"]);
    expect(cells("noisy-routes")).toEqual(["dash", "dash, dash2", "dash"]);
    await expect.element(rows().getByText("CertExpiring")).not.toBeInTheDocument();
    // The read takes the filters, Acknowledged first by included.
    const read = requests.find((u) => u.pathname === "/api/v1/alert-title-statistics");
    expect(read?.searchParams.get("first_acknowledged_by")).toBe("me");
    expect(read?.searchParams.get("team")).toBe("TM0000000000PA");
  });

  test("a title links to the list searched by it, with the filters but not Acknowledged first by, over the period", async () => {
    await renderWithApp(<Table />, ["alert-groups:read"]);
    const link = part().getByRole("link", { name: "KubePodCrashLooping" });
    await expect.element(link).toBeVisible();
    const href = new URL(link.element().getAttribute("href") ?? "", window.location.origin);
    expect(href.pathname).toBe("/alert-groups");
    expect(href.searchParams.get("q")).toBe("KubePodCrashLooping");
    expect(href.searchParams.get("tab")).toBe("all");
    expect(href.searchParams.get("team")).toBe("TM0000000000PA");
    expect(href.searchParams.get("label")).toContain('scope=\\"dash\\"');
    expect(href.searchParams.get("range")).toBe("custom");
    expect(href.searchParams.get("from")).toContain(PERIOD.from);
    expect(href.searchParams.get("to")).toContain(PERIOD.to);
    expect(href.searchParams.has("first_acknowledged_by")).toBe(false);
    expect(href.searchParams.has("period")).toBe(false);
    expect(href.searchParams.has("title")).toBe(false);
  });

  test("the hint says where the figures come from and what the search of a title also matches", async () => {
    await renderWithApp(<Table />, ["alert-groups:read"]);
    await expect
      .element(part().getByTestId("dashboard-part-hint"))
      .toHaveTextContent(
        "Up to 10 titles with the most Alert Groups that started in the period, from their summary rows; a title with a single Alert Group is not listed. A title opens the Alert Group list searched by it with the dashboard's filters: the search also matches Alert Groups whose title or summary only contains it, and those whose lifetime overlaps the period.",
      );
  });

  test("no title with more than one Alert Group says so", async () => {
    answer = () => reply(200, titleRead([]));
    await renderWithApp(<Table />, ["alert-groups:read"]);
    await expect
      .element(part().getByTestId("noisy-empty"))
      .toHaveTextContent("No alert started more than one Alert Group in this period.");
    expect(part().getByRole("table").elements()).toHaveLength(0);
  });

  test("a read that answers 500 shows its error and Try again, which reads it again", async () => {
    answer = () => reply(500, { type: "about:blank", title: "Boom", status: 500 });
    await renderWithApp(<Table />, ["alert-groups:read"]);
    await expect
      .element(part().getByRole("alert"))
      .toHaveTextContent("Something went wrong. Try again.");
    answer = () => reply(200, titleRead(acceptanceTitles()));
    await part().getByRole("button", { name: "Try again" }).click();
    await expect.element(rows().first().getByTestId("noisy-count")).toHaveTextContent("3");
  });

  test("a long title and Route names wrap, and at 360 CSS pixels the table scrolls inside its region", async () => {
    await page.viewport(360, 740);
    const long = "VeryLongAlertNameWithoutSpaces".repeat(4);
    answer = () =>
      reply(
        200,
        titleRead([
          ...acceptanceTitles(),
          {
            title: long,
            alert_group_count: 2,
            reopen_count: 0,
            never_acknowledged_count: 0,
            time_to_resolve: { count: 0, median_seconds: null, p95_seconds: null },
            routes: [{ id: "RT0000000000LO", name: "a-route-with-a-very-long-name-".repeat(3) }],
          },
        ]),
      );
    await renderWithApp(<Table />, ["alert-groups:read"]);
    const region = part().getByRole("region", { name: "Noisy alerts" });
    const link = region.getByRole("link", { name: long });
    await expect.element(link).toBeVisible();
    const el = region.element();
    expect(el.scrollWidth).toBeGreaterThan(el.clientWidth);
    // The long title and the long Route name wrap inside their cells instead of widening the table.
    expect(link.element().getClientRects().length).toBeGreaterThan(1);
    const routes = region.getByTestId("noisy-routes").last().element();
    expect(routes.getBoundingClientRect().height).toBeGreaterThan(30);
    expect(region.getByRole("table").element().getBoundingClientRect().width).toBeLessThan(1000);
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
      document.documentElement.clientWidth,
    );
  });

  test("reads in Russian, with the plural of the titles", async () => {
    await i18n.changeLanguage("ru");
    await renderWithApp(<Table />, ["alert-groups:read"]);
    await expect.element(part().getByRole("heading", { name: "Шумные алерты" })).toBeVisible();
    await expect
      .element(part().getByRole("table", { name: "Шумные алерты: 3 названия" }))
      .toBeVisible();
    expect(
      part()
        .getByRole("columnheader")
        .elements()
        .map((el) => el.textContent),
    ).toEqual([
      "Название",
      "Группы алертов",
      "Переоткрытий",
      "Ни разу не подтверждены",
      "Медиана времени до закрытия",
      "Маршруты",
    ]);
    await hasText(
      part().getByTestId("dashboard-part-hint"),
      "До 10 названий с наибольшим числом групп алертов",
    );
    expect(cells("noisy-resolve")).toEqual(["2 мин", "—", "—"]);
    for (const [count, text] of [
      [1, "Шумные алерты: 1 название"],
      [2, "Шумные алерты: 2 названия"],
      [5, "Шумные алерты: 5 названий"],
      [21, "Шумные алерты: 21 название"],
    ] as const) {
      expect(i18n.t("dashboard.noisy.caption", { count })).toBe(text);
    }
    expect(i18n.t("dashboard.noisy.hint", { count: 1 })).toMatch(/^До 1 названия /);
  });

  test("no title reads in Russian", async () => {
    await i18n.changeLanguage("ru");
    answer = () => reply(200, titleRead([]));
    await renderWithApp(<Table />, ["alert-groups:read"]);
    await expect
      .element(part().getByTestId("noisy-empty"))
      .toHaveTextContent("За этот период ни один алерт не начал больше одной группы.");
  });
});

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Home page with its dashboard in a real browser, against a stubbed API (C-40.FR-1 to FR-3, FR-6 to FR-8, FR-11,
// FR-12, C-40.AC-3, AC-6, AC-7): the section "Dashboard" after "I am an Assignee" and "On call now", for everyone who
// reads Alert Groups and for nobody else, with "Learn more" beside its title to its section of the guide; its header
// with "Period", the filters, "Refresh" and "Open in Statistics"; the
// period and the filters in the URL of the Home page and nowhere else, which every part reads with; "Who was Paged" and
// "Noisy alerts" after the chart; the reads of each part when the page opens, on "Refresh", every
// dashboard.refresh_interval and, for "Open now" alone, on a hint of the live stream; one failing part beside the
// others; the filters in a sheet below 640 CSS pixels; and the Russian texts.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { Permission } from "../api/gen/model";
import i18n from "../i18n";
import { applyHint } from "../lib/live";
import { Route as HomeRoute } from "../routes/index";
import {
  PREVIOUS,
  acceptanceItem,
  acceptancePetr,
  acceptancePrevious,
  acceptanceTitles,
  counts,
  pageRead,
  selectionRead,
  titleRead,
} from "../test/fixtures/dashboard";
import { PETR, reply, seedSession } from "../test/fixtures/schedules";
// The layout is by classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";

const READER: Permission[] = ["alert-groups:read", "schedules:read", "teams:read", "users:read"];
const TEAM = { id: "TM0000000000PA", name: "payments", slug: "payments" };

let requests: URL[] = [];
let failPrevious = false;
let failPages = false;

const BOOM = { type: "about:blank", title: "Boom", status: 500 };

beforeEach(async () => {
  requests = [];
  failPrevious = false;
  failPages = false;
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    requests.push(url);
    switch (url.pathname) {
      case "/api/v1/alert-group-statistics":
        if (url.searchParams.has("to")) {
          return Promise.resolve(
            failPrevious
              ? reply(500, { type: "about:blank", title: "Boom", status: 500 })
              : reply(200, selectionRead(acceptancePrevious(), PREVIOUS)),
          );
        }
        return Promise.resolve(reply(200, selectionRead(acceptanceItem())));
      case "/api/v1/alert-group-counts":
        return Promise.resolve(
          reply(
            200,
            url.searchParams.get("unclaimed") === "true"
              ? counts({ firing: 1 })
              : counts({ firing: 3, acknowledged: 2, snoozed: 1 }),
          ),
        );
      case "/api/v1/page-statistics":
        return Promise.resolve(
          failPages ? reply(500, BOOM) : reply(200, pageRead([acceptancePetr(1)])),
        );
      case "/api/v1/alert-title-statistics":
        return Promise.resolve(reply(200, titleRead(acceptanceTitles())));
      case "/api/v1/alert-groups":
        return Promise.resolve(reply(200, { items: [], next_cursor: null }));
      case "/api/v1/on-call-now":
        return Promise.resolve(reply(200, { items: [] }));
      case "/api/v1/teams":
        return Promise.resolve(reply(200, { items: [TEAM], next_cursor: null }));
      case "/api/v1/user-directory":
        return Promise.resolve(reply(200, { items: [], next_cursor: null }));
      default:
        return Promise.resolve(reply(404, {}));
    }
  });
});

afterEach(async () => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
  await page.viewport(1280, 800);
});

/** The Home route of the application in a router of its own, at the address, with a session of the Permissions. */
async function renderHome(permissions: Permission[] = READER, at = "/") {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "viewer", permissions);
  const root = createRootRoute();
  // The generated route tree wires a file route the same way.
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the options of a file route, as the route tree passes them
  const home = HomeRoute.update({ id: "/", path: "/", getParentRoute: () => root } as any);
  const router = createRouter({
    routeTree: root.addChildren([home]),
    history: createMemoryHistory({ initialEntries: [at] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { queryClient, router };
}

const dashboard = () => page.getByTestId("home-dashboard");
const reads = (path: string) => requests.filter((u) => u.pathname === `/api/v1/${path}`).length;

describe("the Home page", () => {
  test("has the dashboard after I am an Assignee and On call now, for a Viewer who reads Alert Groups", async () => {
    await renderHome();
    await expect
      .element(dashboard().getByRole("heading", { name: "Dashboard", level: 2 }))
      .toBeVisible();
    const sections = [...document.querySelectorAll("[data-testid]")]
      .map((el) => el.getAttribute("data-testid"))
      .filter((id) => id === "i-am-an-assignee" || id === "on-call-now" || id === "home-dashboard");
    expect(sections).toEqual(["i-am-an-assignee", "on-call-now", "home-dashboard"]);
  });

  test("has Learn more beside the title of the dashboard, to its section of the guide in a new tab", async () => {
    await renderHome();
    const link = dashboard().getByRole("link", {
      name: "Learn more: Dashboard (opens in a new tab)",
      exact: true,
    });
    await expect.element(link).toHaveTextContent("Learn more");
    await expect
      .element(link)
      .toHaveAttribute(
        "href",
        "https://muster-io.github.io/muster/latest/concepts/alert-groups/#dashboard",
      );
    await expect.element(link).toHaveAttribute("target", "_blank");
    await expect.element(link).toHaveAttribute("rel", "noopener noreferrer");
    // Beside the title, in the header of the section: before the controls, the figures and the parts.
    const heading = dashboard().getByRole("heading", { name: "Dashboard", level: 2 }).element();
    expect(heading.parentElement?.contains(link.element())).toBe(true);
    expect(
      dashboard()
        .getByRole("link", { name: /^Learn more: / })
        .elements(),
    ).toHaveLength(1);

    await i18n.changeLanguage("ru");
    await expect
      .element(
        dashboard().getByRole("link", {
          name: "Подробнее: Дашборд (откроется в новой вкладке)",
          exact: true,
        }),
      )
      .toHaveTextContent("Подробнее");
  });

  test("shows no dashboard without alert-groups:read", async () => {
    await renderHome(["schedules:read"]);
    await expect.element(page.getByTestId("on-call-now")).toBeVisible();
    expect(dashboard().elements()).toHaveLength(0);
    expect(reads("alert-group-statistics")).toBe(0);
    expect(reads("alert-group-counts")).toBe(0);
    expect(reads("page-statistics")).toBe(0);
    expect(reads("alert-title-statistics")).toBe(0);
  });
});

describe("the dashboard", () => {
  test("has Period, the filters, Refresh and Open in Statistics, on the last 7 days without filters", async () => {
    await renderHome();
    const controls = dashboard().getByRole("group", {
      name: "Period and filters of the dashboard",
    });
    await expect.element(controls.getByLabelText("Period")).toHaveValue("7d");
    const options = controls.getByLabelText("Period").getByRole("option").elements();
    expect(options.map((o) => o.textContent)).toEqual([
      "Last 7 days",
      "Last 30 days",
      "Last 90 days",
      "Custom",
    ]);
    await expect.element(controls.getByRole("button", { name: "Filters" })).toBeVisible();
    await expect.element(controls.getByRole("button", { name: "Refresh" })).toBeVisible();
    const statistics = controls.getByRole("link", { name: "Open in Statistics" });
    await expect.element(statistics).toHaveAttribute("href", "/statistics");
    await expect
      .element(dashboard().getByTestId("figure-alert-groups").getByTestId("figure-value"))
      .toHaveTextContent("5");
  });

  test("keeps the period and the filters in the URL, which Open in Statistics carries", async () => {
    const { router } = await renderHome();
    await dashboard().getByLabelText("Period").selectOptions("30d");
    await expect.poll(() => router.state.location.search).toEqual({ period: "30d" });
    await dashboard().getByRole("button", { name: "Filters" }).click();
    await dashboard().getByLabelText("Team", { exact: true }).selectOptions(TEAM.id);
    await expect.poll(() => router.state.location.search).toEqual({ period: "30d", team: TEAM.id });
    await expect.element(dashboard().getByRole("button", { name: "Filters (1)" })).toBeVisible();
    const href = new URL(
      dashboard()
        .getByRole("link", { name: "Open in Statistics" })
        .element()
        .getAttribute("href") ?? "",
      window.location.origin,
    );
    expect(href.pathname).toBe("/statistics");
    expect(href.searchParams.get("period")).toBe("30d");
    expect(href.searchParams.get("team")).toBe(TEAM.id);
    // Every part reads with the Team; the statistics with the period.
    const last = requests.filter((u) => u.pathname === "/api/v1/alert-group-statistics").at(-2);
    expect(last?.searchParams.get("team")).toBe(TEAM.id);
    expect(last?.searchParams.has("from")).toBe(true);
    // The two tables read the same period and filters: Who was Paged without a time zone, which it has no use for.
    const withTeam = (path: string) =>
      requests.filter((u) => u.pathname === `/api/v1/${path}` && u.searchParams.get("team"));
    await expect.poll(() => withTeam("page-statistics")).toHaveLength(1);
    await expect.poll(() => withTeam("alert-title-statistics")).toHaveLength(1);
    const [pages] = withTeam("page-statistics");
    const [titles] = withTeam("alert-title-statistics");
    for (const read of [pages, titles]) {
      expect(read?.searchParams.get("team")).toBe(TEAM.id);
      expect(read?.searchParams.get("from")).toBe(last?.searchParams.get("from"));
      expect(read?.searchParams.has("group_by")).toBe(false);
    }
    expect(pages?.searchParams.has("time_zone")).toBe(false);
    expect(titles?.searchParams.get("time_zone")).toBe(last?.searchParams.get("time_zone"));
    // The link of a noisy title carries the Team too.
    const link = dashboard().getByRole("link", { name: "KubePodCrashLooping" });
    await expect.element(link).toBeVisible();
    expect(link.element().getAttribute("href")).toContain(`team=${TEAM.id}`);
  });

  test("opens a link with its view, and the bare address on the last 7 days without filters", async () => {
    await renderHome(READER, `/?period=90d&team=${TEAM.id}&first_acknowledged_by=me`);
    await expect.element(dashboard().getByLabelText("Period")).toHaveValue("90d");
    await expect.element(dashboard().getByRole("button", { name: "Filters (2)" })).toBeVisible();
    // The panel opens with the filters a link set, and says what Acknowledged first by does not apply to.
    await expect
      .element(dashboard().getByTestId("first-acknowledged-by-hint"))
      .toHaveTextContent("Not applied to Open now and the links to the Alert Group list.");
    const countReads = requests.filter((u) => u.pathname === "/api/v1/alert-group-counts");
    expect(countReads.length).toBeGreaterThanOrEqual(2);
    for (const u of countReads) {
      expect(u.searchParams.has("first_acknowledged_by")).toBe(false);
    }
    // The tables take it, as the statistics do; the link of a noisy title does not carry it.
    const link = dashboard().getByRole("link", { name: "KubePodCrashLooping" });
    await expect.element(link).toBeVisible();
    for (const path of ["page-statistics", "alert-title-statistics"]) {
      const read = requests.find((u) => u.pathname === `/api/v1/${path}`);
      expect(read?.searchParams.get("first_acknowledged_by"), path).toBe("me");
    }
    expect(link.element().getAttribute("href")).not.toContain("first_acknowledged_by");
    expect(link.element().getAttribute("href")).toContain(`team=${TEAM.id}`);
  });

  test("on a fresh open of the bare address there is no period and no filter", async () => {
    await renderHome(READER, "/");
    await expect.element(dashboard().getByLabelText("Period")).toHaveValue("7d");
    await expect.element(dashboard().getByRole("button", { name: "Filters" })).toBeVisible();
    await expect
      .element(dashboard().getByTestId("figure-alert-groups").getByTestId("figure-change"))
      .toHaveTextContent("+150 % vs the previous 7 days");
  });

  test("Refresh reads every part once; a hint of the stream reads Open now alone", async () => {
    const { queryClient } = await renderHome();
    await expect.element(dashboard().getByTestId("open-now-firing")).toHaveTextContent("3Firing");
    await expect
      .element(dashboard().getByTestId("dashboard-chart-summary"))
      .toHaveTextContent("5 Alert Groups: 2 critical, 3 below critical");
    await expect.element(dashboard().getByTestId("paged-name")).toHaveTextContent("Petr");
    await expect
      .element(dashboard().getByRole("link", { name: "KubePodCrashLooping" }))
      .toBeVisible();
    expect(reads("alert-group-statistics")).toBe(2);
    expect(reads("alert-group-counts")).toBe(2);
    expect(reads("page-statistics")).toBe(1);
    expect(reads("alert-title-statistics")).toBe(1);

    await dashboard().getByRole("button", { name: "Refresh" }).click();
    await expect.poll(() => reads("alert-group-statistics")).toBe(4);
    await expect.poll(() => reads("alert-group-counts")).toBe(4);
    await expect.poll(() => reads("page-statistics")).toBe(2);
    await expect.poll(() => reads("alert-title-statistics")).toBe(2);

    applyHint(queryClient, { type: "alert-group", id: "AG0000000000OM" });
    await expect.poll(() => reads("alert-group-counts")).toBe(6);
    // Once nothing is being read any more, the hint has read the counts and nothing else.
    await expect.poll(() => queryClient.isFetching()).toBe(0);
    expect(reads("alert-group-statistics")).toBe(4);
    expect(reads("page-statistics")).toBe(2);
    expect(reads("alert-title-statistics")).toBe(2);
  });

  test("Who was Paged and Noisy alerts follow the chart, with the numbers of C-40.AC-4 and AC-5", async () => {
    await renderHome();
    await expect.element(dashboard().getByTestId("paged-name")).toHaveTextContent("Petr");
    const parts = [...dashboard().element().querySelectorAll("section[data-testid]")]
      .map((el) => el.getAttribute("data-testid"))
      .filter((id) => id?.endsWith("-part"));
    expect(parts).toEqual(["dashboard-chart-part", "dashboard-paged-part", "dashboard-noisy-part"]);
    const petr = dashboard().getByTestId("paged-row");
    expect(
      ["paged-paged", "paged-calls", "paged-outside", "paged-not-reached", "paged-first"].map(
        (id) => petr.getByTestId(id).element().textContent,
      ),
    ).toEqual(["2", "2", "2", "1", "1"]);
    await expect
      .element(dashboard().getByTestId("noisy-row").first().getByTestId("noisy-count"))
      .toHaveTextContent("3");
  });

  test("a failing table shows its error and Try again, and the other parts their numbers", async () => {
    failPages = true;
    await renderHome();
    const paged = dashboard().getByTestId("dashboard-paged-part");
    await expect.element(paged.getByRole("button", { name: "Try again" })).toBeVisible();
    await expect
      .element(paged.getByRole("alert"))
      .toHaveTextContent("Something went wrong. Try again.");
    await expect
      .element(dashboard().getByTestId("figure-alert-groups").getByTestId("figure-value"))
      .toHaveTextContent("5");
    await expect
      .element(dashboard().getByTestId("dashboard-chart-summary"))
      .toHaveTextContent("5 Alert Groups: 2 critical, 3 below critical");
    await expect.element(dashboard().getByTestId("open-now-firing")).toHaveTextContent("3Firing");
    await expect
      .element(dashboard().getByRole("link", { name: "KubePodCrashLooping" }))
      .toBeVisible();
    failPages = false;
    await paged.getByRole("button", { name: "Try again" }).click();
    await expect.element(paged.getByTestId("paged-name")).toHaveTextContent("Petr");
  });

  test("the tables are read again every dashboard.refresh_interval", async () => {
    // The interval and the clock of the reads' age are fake; setTimeout stays real for the browser's assertions.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    await renderHome();
    await expect.element(dashboard().getByTestId("paged-name")).toHaveTextContent("Petr");
    await expect
      .element(dashboard().getByRole("link", { name: "KubePodCrashLooping" }))
      .toBeVisible();
    expect(reads("page-statistics")).toBe(1);
    expect(reads("alert-title-statistics")).toBe(1);
    await vi.advanceTimersByTimeAsync(4 * 60 * 1000);
    expect(reads("page-statistics")).toBe(1);
    await vi.advanceTimersByTimeAsync(60 * 1000);
    await expect.poll(() => reads("page-statistics")).toBe(2);
    await expect.poll(() => reads("alert-title-statistics")).toBe(2);
  });

  test("a failing part shows its error and Try again, and the others their numbers", async () => {
    failPrevious = true;
    await renderHome();
    // The previous period answers 500: the figures, which compare with it, say so; the chart and Open now do not.
    const figure = dashboard().getByTestId("figure-alert-groups");
    await expect.element(figure.getByRole("button", { name: "Try again" })).toBeVisible();
    await expect
      .element(figure.getByRole("alert"))
      .toHaveTextContent("Something went wrong. Try again.");
    await expect
      .element(
        dashboard().getByTestId("figure-time-to-resolve").getByTestId("dashboard-part-error"),
      )
      .toBeVisible();
    await expect
      .element(dashboard().getByTestId("dashboard-chart-summary"))
      .toHaveTextContent("5 Alert Groups: 2 critical, 3 below critical");
    await expect
      .element(dashboard().getByTestId("open-now-acknowledged"))
      .toHaveTextContent("2Acknowledged");
    failPrevious = false;
    await figure.getByRole("button", { name: "Try again" }).click();
    await expect.element(figure.getByTestId("figure-value")).toHaveTextContent("5");
    await expect
      .element(dashboard().getByTestId("figure-time-to-resolve").getByTestId("figure-value"))
      .toHaveTextContent("30 min");
  });

  test("a part whose read answers 500 shows its error, and the others their numbers", async () => {
    vi.mocked(window.fetch).mockImplementation((input) => {
      const url = new URL(
        typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
        window.location.origin,
      );
      requests.push(url);
      if (url.pathname === "/api/v1/alert-group-counts") {
        return Promise.resolve(reply(500, { type: "about:blank", title: "Boom", status: 500 }));
      }
      if (url.pathname === "/api/v1/alert-group-statistics") {
        return Promise.resolve(
          reply(
            200,
            url.searchParams.has("to")
              ? selectionRead(acceptancePrevious(), PREVIOUS)
              : selectionRead(acceptanceItem()),
          ),
        );
      }
      return Promise.resolve(reply(200, { items: [], next_cursor: null }));
    });
    await renderHome();
    await expect
      .element(
        dashboard().getByTestId("figure-open-now").getByRole("button", { name: "Try again" }),
      )
      .toBeVisible();
    await expect
      .element(dashboard().getByTestId("figure-alert-groups").getByTestId("figure-value"))
      .toHaveTextContent("5");
    await expect
      .element(dashboard().getByTestId("dashboard-chart-summary"))
      .toHaveTextContent("5 Alert Groups: 2 critical, 3 below critical");
  });

  test("below 640 CSS pixels the filters open in a sheet, and nothing scrolls sideways", async () => {
    await page.viewport(360, 740);
    await renderHome();
    await expect
      .element(dashboard().getByTestId("figure-alert-groups").getByTestId("figure-value"))
      .toHaveTextContent("5");
    await dashboard().getByRole("button", { name: "Filters" }).click();
    const sheet = page.getByRole("dialog", { name: "Filters" });
    await expect.element(sheet.getByLabelText("Team", { exact: true })).toBeVisible();
    await sheet.getByRole("button", { name: "Show dashboard" }).click();
    await expect.element(sheet).not.toBeInTheDocument();
    // The figures stack in one column.
    const boxes = ["figure-alert-groups", "figure-time-to-acknowledge", "figure-open-now"].map(
      (id) => page.getByTestId(id).element().getBoundingClientRect(),
    );
    expect(new Set(boxes.map((b) => Math.round(b.left))).size).toBe(1);
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
      document.documentElement.clientWidth,
    );
  });

  test("reads in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderHome();
    await expect
      .element(dashboard().getByRole("heading", { name: "Дашборд", level: 2 }))
      .toBeVisible();
    await expect.element(dashboard().getByLabelText("Период")).toHaveValue("7d");
    await expect.element(dashboard().getByRole("button", { name: "Обновить" })).toBeVisible();
    await expect
      .element(dashboard().getByRole("link", { name: "Открыть в статистике" }))
      .toBeVisible();
    await expect
      .element(dashboard().getByRole("heading", { name: "Объём и время по дням" }))
      .toBeVisible();
    await expect.element(dashboard().getByRole("heading", { name: "Кого звали" })).toBeVisible();
    await expect.element(dashboard().getByRole("heading", { name: "Шумные алерты" })).toBeVisible();
    await expect
      .element(dashboard().getByRole("columnheader", { name: "Вне рабочего времени" }))
      .toBeVisible();
  });
});

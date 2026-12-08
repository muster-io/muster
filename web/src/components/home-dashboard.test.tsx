// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Home page with its dashboard in a real browser, against a stubbed API (C-40.FR-1 to FR-3, FR-8, FR-11, C-40.AC-3,
// AC-6, AC-7): the section "Dashboard" after "I am an Assignee" and "On call now", for everyone who reads Alert Groups
// and for nobody else; its header with "Period", the filters, "Refresh" and "Open in Statistics"; the period and the
// filters in the URL of the Home page and nowhere else; the reads of each part when the page opens, on "Refresh" and,
// for "Open now" alone, on a hint of the live stream; one failing part beside the others; the filters in a sheet below
// 640 CSS pixels; and the Russian texts.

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
  acceptancePrevious,
  counts,
  selectionRead,
} from "../test/fixtures/dashboard";
import { PETR, reply, seedSession } from "../test/fixtures/schedules";
// The layout is by classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";

const READER: Permission[] = ["alert-groups:read", "schedules:read", "teams:read", "users:read"];
const TEAM = { id: "TM0000000000PA", name: "payments", slug: "payments" };

let requests: URL[] = [];
let failPrevious = false;

beforeEach(async () => {
  requests = [];
  failPrevious = false;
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

  test("shows no dashboard without alert-groups:read", async () => {
    await renderHome(["schedules:read"]);
    await expect.element(page.getByTestId("on-call-now")).toBeVisible();
    expect(dashboard().elements()).toHaveLength(0);
    expect(reads("alert-group-statistics")).toBe(0);
    expect(reads("alert-group-counts")).toBe(0);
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
  });

  test("opens a link with its view, and the bare address on the last 7 days without filters", async () => {
    await renderHome(READER, `/?period=90d&team=${TEAM.id}&first_acknowledged_by=me`);
    await expect.element(dashboard().getByLabelText("Period")).toHaveValue("90d");
    await expect.element(dashboard().getByRole("button", { name: "Filters (2)" })).toBeVisible();
    // The panel opens with the filters a link set, and says what Acknowledged first by does not apply to.
    await expect
      .element(dashboard().getByTestId("first-acknowledged-by-hint"))
      .toHaveTextContent("Not applied to Open now and its links.");
    const countReads = requests.filter((u) => u.pathname === "/api/v1/alert-group-counts");
    expect(countReads.length).toBeGreaterThanOrEqual(2);
    for (const u of countReads) {
      expect(u.searchParams.has("first_acknowledged_by")).toBe(false);
    }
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
    expect(reads("alert-group-statistics")).toBe(2);
    expect(reads("alert-group-counts")).toBe(2);

    await dashboard().getByRole("button", { name: "Refresh" }).click();
    await expect.poll(() => reads("alert-group-statistics")).toBe(4);
    await expect.poll(() => reads("alert-group-counts")).toBe(4);

    applyHint(queryClient, { type: "alert-group", id: "AG0000000000OM" });
    await expect.poll(() => reads("alert-group-counts")).toBe(6);
    await new Promise((done) => setTimeout(done, 300));
    expect(reads("alert-group-statistics")).toBe(4);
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
  });
});

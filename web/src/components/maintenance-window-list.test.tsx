// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The list of Maintenance windows in a real browser, against a stand-in API (C-34.FR-20): the active, planned and ended
// windows with their object linked to its page, state, start and end in the time zone of the profile, reason and who
// opened them; the filters by state and by kind of object, kept by the page in the URL and sent to the API; "End now"
// and "Delete" with maintenance:write, none of the buttons for a Viewer — in English and in Russian.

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
import {
  type MaintenanceApi,
  installMaintenanceApi,
  maintenanceWindow,
  newMaintenanceApi,
  requestsTo,
} from "../test/fixtures/maintenance-windows";
import { PETR, seedSession } from "../test/fixtures/schedules";
import { MaintenanceWindowList, type MaintenanceWindowSearch } from "./maintenance-window-list";

/** Wednesday 9 December 2026, 10:00 UTC: 11:00 in Berlin, the profile's time zone. */
const NOW = new Date("2026-12-09T10:00:00Z");
const WRITER: Permission[] = ["maintenance:read", "maintenance:write"];
const VIEWER: Permission[] = ["maintenance:read"];

let api: MaintenanceApi;

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  api = newMaintenanceApi(NOW);
  api.windows = [
    maintenanceWindow({
      id: "MW0000000000AC",
      end: "2026-12-09T10:30:00Z",
      reason: "deploy",
    }),
    maintenanceWindow({
      id: "MW0000000000PL",
      object: { type: "integration", id: "IN0000000000AM", name: "am-prod" },
      start: "2026-12-12T01:00:00Z",
      end: "2026-12-12T03:00:00Z",
      reason: "",
      created_by: {
        kind: "service_account",
        id: "SA0000000000CI",
        name: "ci",
        deactivated: false,
      },
    }),
    maintenanceWindow({
      id: "MW0000000000EN",
      object: { type: "route", id: "RT0000000000DB", name: "Databases" },
      start: "2026-12-08T09:00:00Z",
      end: "2026-12-08T10:00:00Z",
      closed_at: "2026-12-08T10:00:00Z",
      reason: "reindex",
      created_by: { kind: "user", id: "SR0000000000RI", name: "rita", deactivated: true },
    }),
  ];
  installMaintenanceApi(api);
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

async function renderList(permissions: Permission[], search: MaintenanceWindowSearch = {}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "responder", permissions);
  const onSearch = vi.fn();
  const root = createRootRoute({
    component: () => <MaintenanceWindowList search={search} onSearch={onSearch} />,
  });
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ["/maintenance-windows"] }),
  });
  const screen = await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { onSearch, screen };
}

const table = (name = "Maintenance windows") => page.getByRole("table", { name });
const row = (text: string) => table().getByRole("row").filter({ hasText: text });

/** The texts of the cells of a row. */
function cells(text: string): string[] {
  return row(text)
    .getByRole("cell")
    .elements()
    .map((c) => c.textContent ?? "");
}

describe("MaintenanceWindowList", () => {
  test("lists the windows, the latest start first, with object, state, start, end, reason and who opened them", async () => {
    await renderList(VIEWER);
    await expect.element(row("am-prod")).toBeVisible();
    expect(
      table()
        .getByRole("columnheader")
        .elements()
        .map((h) => h.textContent),
    ).toEqual(["Object", "State", "Start", "End", "Reason", "Opened by"]);
    expect(cells("am-prod")).toEqual([
      "Integrationam-prod",
      "Planned",
      "Sat, Dec 12, 02:00",
      "Sat, Dec 12, 04:00",
      "No reason given",
      "ci (service account)",
    ]);
    expect(cells("payments")).toEqual([
      "Teampayments",
      "Active",
      "10:30",
      "11:30",
      "deploy",
      "admin",
    ]);
    expect(cells("Databases")).toEqual([
      "RouteDatabases",
      "Ended",
      "Tue, Dec 8, 10:00",
      "Tue, Dec 8, 11:00",
      "reindex",
      "rita (deactivated)",
    ]);
    const order = table()
      .getByTestId("maintenance-list-object")
      .elements()
      .map((e) => e.textContent);
    expect(order).toEqual(["Integrationam-prod", "Teampayments", "RouteDatabases"]);
    await expect
      .element(table().getByRole("link", { name: "payments" }))
      .toHaveAttribute("href", "/teams/TM0000000000PA");
    await expect
      .element(table().getByRole("link", { name: "am-prod" }))
      .toHaveAttribute("href", "/integrations/IN0000000000AM");
    await expect
      .element(table().getByRole("link", { name: "Databases" }))
      .toHaveAttribute("href", "/routes/RT0000000000DB");
    // A Viewer sees none of the buttons.
    expect(table().getByRole("button").elements()).toHaveLength(0);
  });

  test("the filters change the search, and the search filters the read by state and kind of object", async () => {
    const { onSearch, screen } = await renderList(VIEWER);
    await page.getByLabelText("State").selectOptions("Ended");
    expect(onSearch).toHaveBeenLastCalledWith({ state: "ended" });
    await page.getByLabelText("Object type").selectOptions("Teams");
    expect(onSearch).toHaveBeenLastCalledWith({ object_type: "team" });
    await screen.unmount();
    await renderList(VIEWER, { state: "active", object_type: "team" });
    await expect.element(row("payments")).toBeVisible();
    expect(row("am-prod").elements()).toHaveLength(0);
    const reads = requestsTo(api, "GET", "/api/v1/maintenance-windows").map((r) => r.url);
    expect(reads.some((u) => u.includes("state=active") && u.includes("object_type=team"))).toBe(
      true,
    );
  });

  test("an empty filtered list says so", async () => {
    await renderList(VIEWER, { state: "planned", object_type: "team" });
    await expect
      .element(page.getByText("No Maintenance windows match these filters."))
      .toBeVisible();
  });

  test("with maintenance:write an active window has End now and a planned one Delete", async () => {
    await renderList(WRITER);
    await expect.element(row("payments").getByRole("button", { name: "End now" })).toBeVisible();
    await expect.element(row("am-prod").getByRole("button", { name: "Delete" })).toBeVisible();
    expect(row("Databases").getByRole("button").elements()).toHaveLength(0);
    await row("payments").getByRole("button", { name: "End now" }).click();
    await expect.element(row("payments").getByText("Ended")).toBeVisible();
    await row("am-prod").getByRole("button", { name: "Delete" }).click();
    await expect.element(row("am-prod")).not.toBeInTheDocument();
    expect(requestsTo(api, "POST", "/api/v1/maintenance-windows/MW0000000000AC/end")).toHaveLength(
      1,
    );
    expect(requestsTo(api, "DELETE", "/api/v1/maintenance-windows/MW0000000000PL")).toHaveLength(1);
  });

  test("reads in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderList(WRITER);
    await expect.element(table("Окна обслуживания").getByRole("row").nth(1)).toBeVisible();
    expect(
      table("Окна обслуживания")
        .getByRole("columnheader")
        .elements()
        .map((h) => h.textContent),
    ).toEqual(["Объект", "Состояние", "Начало", "Конец", "Причина", "Кто открыл", "Действия"]);
    const states = table("Окна обслуживания")
      .getByTestId("maintenance-list-state")
      .elements()
      .map((e) => e.textContent);
    expect(states).toEqual(["Запланировано", "Идёт", "Закончилось"]);
    await expect.element(page.getByLabelText("Состояние")).toBeVisible();
    await expect.element(page.getByLabelText("Тип объекта")).toBeVisible();
    await expect
      .element(table("Окна обслуживания").getByRole("button", { name: "Закончить сейчас" }))
      .toBeVisible();
  });
});

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The section "Maintenance windows" with the banner of its page in a real browser, against a stand-in API (C-34.FR-20,
// C-34.AC-1, AC-16): the Team section with its hint, "Start maintenance" from a preset that shows the banner "In a
// Maintenance window until {time}: 0 Alert Groups kept back." and one active window with "End now" and "Change"; the
// banner counts an Alert Group kept back live, on a hint; "End now" removes it; a planned window has "Delete"; the
// buttons of a window are described by its state and span; a Responder who may not edit the Team ends the window; a
// Viewer sees the windows without a button; the Route and the Integration have the same section without the hint — in
// English and in Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { useGetIntegration } from "../api/gen/endpoints/integrations/integrations";
import { useGetRoute } from "../api/gen/endpoints/routes/routes";
import { useGetTeam } from "../api/gen/endpoints/teams/teams";
import type { MaintenanceWindowObject, ObjectMaintenance, Permission } from "../api/gen/model";
import i18n from "../i18n";
import { applyHint } from "../lib/live";
import {
  type MaintenanceApi,
  PAYMENTS,
  describedAs,
  installMaintenanceApi,
  maintenanceWindow,
  newMaintenanceApi,
  requestsTo,
} from "../test/fixtures/maintenance-windows";
import { PETR, hasText, seedSession } from "../test/fixtures/schedules";
import { MaintenanceWindowBanner } from "./maintenance-window-banner";
// The dialog is laid out by its classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { MaintenanceWindowsSection } from "./maintenance-windows-section";

/** Wednesday 9 December 2026, 10:00 UTC: 11:00 in Berlin, the profile's time zone. */
const NOW = new Date("2026-12-09T10:00:00Z");
const WRITER: Permission[] = ["teams:read", "teams:write", "maintenance:read", "maintenance:write"];
/** A Responder who is not in the Team and may not edit it, but may end its windows. */
const RESPONDER: Permission[] = ["teams:read", "maintenance:read", "maintenance:write"];
const VIEWER: Permission[] = ["teams:read", "maintenance:read"];
const ROUTE = { type: "route", id: "RT0000000000DB", name: "Databases" } as const;
const INTEGRATION = { type: "integration", id: "IN0000000000AM", name: "am-prod" } as const;

let api: MaintenanceApi;
let queryClient: QueryClient;

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  api = newMaintenanceApi(NOW);
  installMaintenanceApi(api);
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

/** The banner and the section of a page, over the maintenance of the object's read. */
function Page({
  object,
  maintenance,
}: {
  object: MaintenanceWindowObject;
  maintenance: ObjectMaintenance | undefined;
}) {
  return (
    <>
      <MaintenanceWindowBanner maintenance={maintenance} />
      <MaintenanceWindowsSection object={object} maintenance={maintenance} />
    </>
  );
}

function TeamPage() {
  const read = useGetTeam(PAYMENTS.id);
  return <Page object={{ ...PAYMENTS }} maintenance={read.data?.maintenance} />;
}

function RoutePage() {
  const read = useGetRoute(ROUTE.id);
  return <Page object={{ ...ROUTE }} maintenance={read.data?.maintenance} />;
}

function IntegrationPage() {
  const read = useGetIntegration(INTEGRATION.id);
  return <Page object={{ ...INTEGRATION }} maintenance={read.data?.maintenance} />;
}

async function renderPage(
  permissions: Permission[],
  which: "team" | "route" | "integration" = "team",
) {
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "responder", permissions);
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        {which === "team" ? <TeamPage /> : which === "route" ? <RoutePage /> : <IntegrationPage />}
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const section = () => page.getByTestId("maintenance-windows-section");
const banner = () => page.getByTestId("maintenance-banner");
const rows = () => page.getByTestId("maintenance-window");
const button = (name: string) => section().getByRole("button", { name, exact: true });

const TEAM_HINT =
  "Keeps back an Alert Group only while every Team of its Alerts is in a Maintenance window: Alert Groups shared with Teams outside a window are still delivered.";

describe("the Team section", () => {
  test("starts a window from a preset, counts an Alert Group kept back live, and End now removes the banner", async () => {
    await renderPage(WRITER);
    await expect
      .element(section().getByRole("heading", { name: "Maintenance windows", level: 2 }))
      .toBeVisible();
    await expect.element(page.getByTestId("maintenance-team-hint")).toHaveTextContent(TEAM_HINT);
    await expect
      .element(page.getByTestId("maintenance-windows-empty"))
      .toHaveTextContent("No active or planned Maintenance windows.");
    await expect.element(banner()).not.toBeInTheDocument();

    // Start maintenance → 30 minutes, Reason "deploy".
    await button("Start maintenance").click();
    const dialog = page.getByRole("dialog", { name: "Start maintenance" });
    await expect.element(dialog).toBeVisible();
    await hasText(dialog, "Team payments: nothing new is delivered for the Alert Groups");
    await dialog.getByText("30 minutes", { exact: true }).click();
    await expect.element(dialog.getByRole("radio", { name: "30 minutes" })).toBeChecked();
    await dialog.getByLabelText("Reason").fill("deploy");
    await dialog.getByRole("button", { name: "Start maintenance" }).click();
    await expect.element(dialog).not.toBeInTheDocument();
    // A minute back, which the server opens at its now, 11:00.
    expect(requestsTo(api, "POST", "/api/v1/maintenance-windows")[0]?.body).toMatchObject({
      start: "2026-12-09T10:59:00+01:00",
      end: "2026-12-09T11:30:00+01:00",
      reason: "deploy",
    });
    await expect
      .element(banner())
      .toHaveTextContent("In a Maintenance window until 11:30: 0 Alert Groups kept back.");
    await expect.element(rows()).toHaveLength(1);
    const row = rows().first();
    await expect.element(row.getByTestId("maintenance-window-state")).toHaveTextContent("Active");
    await expect
      .element(row.getByTestId("maintenance-window-span"))
      .toHaveTextContent("11:00 – 11:30");
    await expect.element(row.getByTestId("maintenance-window-reason")).toHaveTextContent("deploy");
    await expect
      .element(row.getByTestId("maintenance-window-opener"))
      .toHaveTextContent("Opened by admin");
    await expect.element(row.getByRole("button", { name: "End now" })).toBeVisible();
    await expect.element(row.getByRole("button", { name: "Change" })).toBeVisible();
    await expect.element(row.getByRole("button", { name: "Delete" })).not.toBeInTheDocument();

    // An Alert Group kept back: the hint of the Alert Group reads the Team again, without a reload.
    api.keptBack = 1;
    applyHint(queryClient, { type: "alert-groups", id: null });
    await expect
      .element(banner())
      .toHaveTextContent("In a Maintenance window until 11:30: 1 Alert Group kept back.");

    await row.getByRole("button", { name: "End now" }).click();
    await expect.element(banner()).not.toBeInTheDocument();
    await expect
      .element(page.getByTestId("maintenance-windows-empty"))
      .toHaveTextContent("No active or planned Maintenance windows.");
    expect(
      requestsTo(api, "POST", `/api/v1/maintenance-windows/${api.windows[0]?.id ?? ""}/end`),
    ).toHaveLength(1);
  });

  test("lists a planned window after the active one, with Delete, and Delete removes it", async () => {
    api.windows = [
      maintenanceWindow({
        id: "MW0000000000PL",
        start: "2026-12-12T01:00:00Z",
        end: "2026-12-12T03:00:00Z",
        reason: "Alertmanager upgrade",
        urgent_passes: true,
      }),
      maintenanceWindow({ id: "MW0000000000AC", end: "2026-12-09T10:30:00Z" }),
    ];
    await renderPage(WRITER);
    await expect.element(rows()).toHaveLength(2);
    const [active, planned] = [rows().nth(0), rows().nth(1)];
    await expect.element(active).toHaveAttribute("data-state", "active");
    await expect.element(planned).toHaveAttribute("data-state", "planned");
    await expect
      .element(planned.getByTestId("maintenance-window-state"))
      .toHaveTextContent("Planned");
    await expect
      .element(planned.getByTestId("maintenance-window-span"))
      .toHaveTextContent("Sat, Dec 12, 02:00 – 04:00");
    await expect
      .element(planned.getByTestId("maintenance-window-urgent"))
      .toHaveTextContent("Lets Urgent Alert Groups through");
    await expect.element(planned.getByRole("button", { name: "End now" })).not.toBeInTheDocument();
    await expect.element(planned.getByRole("button", { name: "Change" })).toBeVisible();
    // The two "Change" buttons, told apart by a screen reader through the state and the span of their window.
    const changes = section().getByRole("button", { name: "Change" }).elements();
    expect(changes).toHaveLength(2);
    await expect
      .element(describedAs(changes, "Active 10:30 – 11:30"))
      .toHaveAccessibleDescription("Active 10:30 – 11:30");
    const deleteButton = describedAs(
      section().getByRole("button", { name: "Delete" }).elements(),
      "Planned Sat, Dec 12, 02:00 – 04:00",
    );
    await expect.element(describedAs(changes, "Planned Sat, Dec 12, 02:00 – 04:00")).toBeVisible();
    await expect
      .element(
        describedAs(
          section().getByRole("button", { name: "End now" }).elements(),
          "Active 10:30 – 11:30",
        ),
      )
      .toHaveAccessibleName("End now");
    await userEvent.click(deleteButton);
    await expect.element(rows()).toHaveLength(1);
    await expect.element(rows().first()).toHaveAttribute("data-state", "active");
    const [remove] = requestsTo(api, "DELETE", "/api/v1/maintenance-windows/MW0000000000PL");
    expect(remove?.ifMatch).toBe('"1"');
  });

  test("Plan a window lists the new window as planned", async () => {
    await renderPage(WRITER);
    await button("Plan a window").click();
    const dialog = page.getByRole("dialog", { name: "Plan a window" });
    await dialog.getByLabelText("Start", { exact: true }).fill("2026-12-12T02:00");
    await dialog.getByLabelText("End", { exact: true }).fill("2026-12-12T04:00");
    await dialog.getByRole("button", { name: "Plan a window" }).click();
    await expect.element(dialog).not.toBeInTheDocument();
    await expect.element(rows()).toHaveLength(1);
    await expect.element(rows().first()).toHaveAttribute("data-state", "planned");
    await expect
      .element(rows().first().getByTestId("maintenance-window-span"))
      .toHaveTextContent("Sat, Dec 12, 02:00 – 04:00");
    await expect.element(banner()).not.toBeInTheDocument();
  });

  test("Change opens the form with the window, and the saved end shows", async () => {
    api.windows = [maintenanceWindow({ id: "MW0000000000AC", end: "2026-12-09T10:30:00Z" })];
    await renderPage(WRITER);
    await rows().first().getByRole("button", { name: "Change" }).click();
    const dialog = page.getByRole("dialog", { name: "Change the Maintenance window" });
    await dialog.getByLabelText("End", { exact: true }).fill("2026-12-09T13:00");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect.element(dialog).not.toBeInTheDocument();
    await expect
      .element(rows().first().getByTestId("maintenance-window-span"))
      .toHaveTextContent("10:30 – 13:00");
    await expect
      .element(banner())
      .toHaveTextContent("In a Maintenance window until 13:00: 0 Alert Groups kept back.");
  });

  test("a Responder who may not edit the Team ends its window", async () => {
    api.windows = [maintenanceWindow({ id: "MW0000000000AC", end: "2026-12-09T10:30:00Z" })];
    api.keptBack = 1;
    await renderPage(RESPONDER);
    await hasText(banner(), ": 1 Alert Group kept back.");
    await rows().first().getByRole("button", { name: "End now" }).click();
    await expect.element(banner()).not.toBeInTheDocument();
    expect(requestsTo(api, "POST", "/api/v1/maintenance-windows/MW0000000000AC/end")).toHaveLength(
      1,
    );
  });

  test("End now of a window that ended meanwhile says so", async () => {
    api.windows = [maintenanceWindow({ id: "MW0000000000AC", end: "2026-12-09T10:30:00Z" })];
    await renderPage(WRITER);
    api.refuse = { status: 409, code: "maintenance_window_ended" };
    await rows().first().getByRole("button", { name: "End now" }).click();
    await expect
      .element(page.getByTestId("maintenance-window-error"))
      .toHaveTextContent("This window has already ended.");
  });

  test("a Viewer sees the windows and the banner without a button", async () => {
    api.windows = [
      maintenanceWindow({ id: "MW0000000000AC", end: "2026-12-09T10:30:00Z" }),
      maintenanceWindow({
        id: "MW0000000000PL",
        start: "2026-12-12T01:00:00Z",
        end: "2026-12-12T03:00:00Z",
      }),
    ];
    await renderPage(VIEWER);
    await expect.element(rows()).toHaveLength(2);
    await expect.element(banner()).toBeVisible();
    await expect.element(page.getByTestId("maintenance-team-hint")).toBeVisible();
    expect(section().getByRole("button").elements()).toHaveLength(0);
  });

  test("shows nothing without maintenance:read", async () => {
    await renderPage(["teams:read"]);
    await vi.waitFor(() =>
      expect(api.requests.some((r) => r.url.startsWith("/api/v1/teams/"))).toBe(true),
    );
    await expect.element(section()).not.toBeInTheDocument();
    expect(api.requests.filter((r) => r.url.startsWith("/api/v1/maintenance-windows"))).toEqual([]);
  });

  test("reads in Russian, with the banner's number", async () => {
    await i18n.changeLanguage("ru");
    api.windows = [maintenanceWindow({ id: "MW0000000000AC", end: "2026-12-09T10:30:00Z" })];
    api.keptBack = 1;
    await renderPage(WRITER);
    await expect
      .element(section().getByRole("heading", { name: "Окна обслуживания", level: 2 }))
      .toBeVisible();
    await hasText(
      page.getByTestId("maintenance-team-hint"),
      "Удерживает группу алертов, только пока в окне обслуживания все команды её алертов: группы, общие с командами вне окна, по-прежнему доставляются.",
    );
    await expect
      .element(banner())
      .toHaveTextContent("В окне обслуживания до 11:30: удержано групп алертов — 1.");
    for (const name of [
      "Начать обслуживание",
      "Запланировать окно",
      "Закончить сейчас",
      "Изменить",
    ]) {
      await expect.element(section().getByRole("button", { name, exact: true })).toBeVisible();
    }
    await expect
      .element(rows().first().getByTestId("maintenance-window-state"))
      .toHaveTextContent("Идёт");
    await expect
      .element(rows().first().getByTestId("maintenance-window-opener"))
      .toHaveTextContent("Кто открыл: admin");
  });
});

describe("the Route and Integration sections", () => {
  test("the Route has the same section, without the Team hint", async () => {
    api = newMaintenanceApi(NOW, { ...ROUTE });
    vi.restoreAllMocks();
    installMaintenanceApi(api);
    await renderPage(WRITER, "route");
    await expect.element(button("Start maintenance")).toBeVisible();
    await expect.element(button("Plan a window")).toBeVisible();
    await expect.element(page.getByTestId("maintenance-team-hint")).not.toBeInTheDocument();
    await button("Start maintenance").click();
    const dialog = page.getByRole("dialog", { name: "Start maintenance" });
    await hasText(dialog, "Route Databases: nothing new is delivered");
    await dialog.getByText("4 hours", { exact: true }).click();
    await dialog.getByRole("button", { name: "Start maintenance" }).click();
    await expect
      .element(banner())
      .toHaveTextContent("In a Maintenance window until 15:00: 0 Alert Groups kept back.");
    expect(requestsTo(api, "POST", "/api/v1/maintenance-windows")[0]?.body?.object).toEqual({
      type: "route",
      id: ROUTE.id,
    });
    expect(
      api.requests.some(
        (r) =>
          r.url.startsWith("/api/v1/maintenance-windows?") &&
          r.url.includes("object_type=route") &&
          r.url.includes(`object_id=${ROUTE.id}`) &&
          r.url.includes("state=planned"),
      ),
    ).toBe(true);
  });

  test("the Integration shows the banner with the count of its Alert Groups kept back", async () => {
    api = newMaintenanceApi(NOW, { ...INTEGRATION });
    vi.restoreAllMocks();
    installMaintenanceApi(api);
    api.windows = [
      maintenanceWindow({
        id: "MW0000000000IN",
        object: { ...INTEGRATION },
        end: "2026-12-09T11:00:00Z",
      }),
      maintenanceWindow({
        id: "MW0000000000IP",
        object: { ...INTEGRATION },
        start: "2026-12-12T01:00:00Z",
        end: "2026-12-12T03:00:00Z",
      }),
    ];
    api.keptBack = 3;
    await renderPage(WRITER, "integration");
    await expect
      .element(banner())
      .toHaveTextContent("In a Maintenance window until 12:00: 3 Alert Groups kept back.");
    await expect.element(rows()).toHaveLength(2);
    await expect.element(rows().nth(1)).toHaveAttribute("data-state", "planned");
    await expect.element(page.getByTestId("maintenance-team-hint")).not.toBeInTheDocument();
  });
});

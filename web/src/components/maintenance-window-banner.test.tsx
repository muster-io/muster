// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The banner of an object in maintenance in a real browser (C-34.FR-20, C-34.AC-16): nothing while no window is active;
// "In a Maintenance window until {time}: {N} Alert Groups kept back." with the latest end of the active windows in the
// time zone of the profile, the time alone today and with its date on another day, the singular for one Alert Group;
// in Russian with the same text for every number.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { ObjectMaintenance } from "../api/gen/model";
import i18n from "../i18n";
import { maintenanceWindow, objectMaintenance } from "../test/fixtures/maintenance-windows";
import { PETR, hasText, seedSession } from "../test/fixtures/schedules";
import { MaintenanceWindowBanner } from "./maintenance-window-banner";

/** Wednesday 9 December 2026, 10:00 UTC: 11:00 in Berlin, the profile's time zone. */
const NOW = new Date("2026-12-09T10:00:00Z");

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.useRealTimers();
  await i18n.changeLanguage("en");
});

async function renderBanner(maintenance: ObjectMaintenance | undefined) {
  const queryClient = new QueryClient();
  seedSession(queryClient, PETR, "responder", ["maintenance:read"]);
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <p>page</p>
        <MaintenanceWindowBanner maintenance={maintenance} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const banner = () => page.getByTestId("maintenance-banner");

describe("MaintenanceWindowBanner", () => {
  test("shows nothing without an active window or without maintenance:read", async () => {
    await renderBanner(objectMaintenance([], 0));
    await expect.element(page.getByText("page")).toBeVisible();
    await expect.element(banner()).not.toBeInTheDocument();
  });

  test("names the end today and the Alert Groups kept back", async () => {
    await renderBanner(objectMaintenance([maintenanceWindow({ end: "2026-12-09T10:30:00Z" })], 0));
    await expect
      .element(banner())
      .toHaveTextContent("In a Maintenance window until 11:30: 0 Alert Groups kept back.");
  });

  test("says one Alert Group in the singular, and three in the plural", async () => {
    const screen = await renderBanner(
      objectMaintenance([maintenanceWindow({ end: "2026-12-09T10:30:00Z" })], 1),
    );
    await expect
      .element(banner())
      .toHaveTextContent("In a Maintenance window until 11:30: 1 Alert Group kept back.");
    await screen.rerender(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={new QueryClient()}>
          <MaintenanceWindowBanner
            maintenance={objectMaintenance([maintenanceWindow({ end: "2026-12-09T10:30:00Z" })], 3)}
          />
        </QueryClientProvider>
      </I18nextProvider>,
    );
    await hasText(banner(), ": 3 Alert Groups kept back.");
  });

  test("names the latest end of several active windows, with its date when it is not today", async () => {
    await renderBanner(
      objectMaintenance(
        [
          maintenanceWindow({ id: "MW0000000000A1", end: "2026-12-09T10:30:00Z" }),
          maintenanceWindow({ id: "MW0000000000A2", end: "2026-12-10T07:00:00Z" }),
        ],
        2,
      ),
    );
    await expect
      .element(banner())
      .toHaveTextContent(
        "In a Maintenance window until Thu, Dec 10, 08:00: 2 Alert Groups kept back.",
      );
  });

  test("reads in Russian with the same words for every number", async () => {
    await i18n.changeLanguage("ru");
    for (const [count, text] of [
      [1, "В окне обслуживания до 11:30: удержано групп алертов — 1."],
      [3, "В окне обслуживания до 11:30: удержано групп алертов — 3."],
      [5, "В окне обслуживания до 11:30: удержано групп алертов — 5."],
    ] as const) {
      const screen = await renderBanner(
        objectMaintenance([maintenanceWindow({ end: "2026-12-09T10:30:00Z" })], count),
      );
      await expect.element(banner()).toHaveTextContent(text);
      await screen.unmount();
    }
  });
});

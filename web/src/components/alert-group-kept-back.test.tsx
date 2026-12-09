// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A kept-back Alert Group in a real browser (C-34.FR-20, C-34.AC-16): the banner "Kept back by the Maintenance window
// of {object} until {time}: nothing is delivered and no Escalation chain runs." with a link to the page of the window's
// object, the end in the time zone of the profile with its date when it is not today, several windows named together
// in the plural, a name with markup shown as text, no link without the Permission to read the object, nothing while
// the Alert Group is not kept back, and the Russian texts; when the windows stop keeping it back by their ends alone;
// the badge "Kept back"; and its Commands, which stay enabled (C-34.FR-10).

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import type { ReactNode } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { MaintenanceWindowRef, Permission } from "../api/gen/model";
import i18n from "../i18n";
import { alertGroup } from "../test/fixtures/alert-groups";
import { PETR, seedSession } from "../test/fixtures/schedules";
import { KeptBackBadge, KeptBackBanner, keptBackUntil } from "./alert-group-kept-back";
import { CommandButtons } from "./command-buttons";

/** Wednesday 9 December 2026, 10:00 UTC: 11:00 in Berlin, the profile's time zone. */
const NOW = new Date("2026-12-09T10:00:00Z");
const READS: Permission[] = ["integrations:read", "routes:read", "teams:read"];

function windowRef(
  type: "integration" | "route" | "team",
  id: string,
  name: string,
  end: string,
  windowId = `MW00000000${id.slice(-4)}`,
): MaintenanceWindowRef {
  return { id: windowId, object: { type, id, name }, start: "2026-12-09T09:30:00Z", end };
}

const PAYMENTS = (end = "2026-12-09T10:30:00Z") =>
  windowRef("team", "TM0000000000PA", "payments", end);
const SEARCH = (end = "2026-12-09T11:00:00Z") => windowRef("team", "TM0000000000SE", "search", end);

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

async function renderIn(node: ReactNode, permissions: Permission[] = READS) {
  const rootRoute = createRootRoute({ component: () => <>{node}</> });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(queryClient, PETR, "responder", ["alert-groups:read", ...permissions]);
  const screen = await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return screen;
}

const banner = () => page.getByTestId("kept-back-banner");

describe("keptBackUntil", () => {
  test("is undefined without a window", () => {
    expect(keptBackUntil([])).toBeUndefined();
  });

  test("holds a Route's windows until the last of them ends", () => {
    expect(
      keptBackUntil([
        windowRef("route", "RT0000000000DB", "Databases", "2026-12-09T11:00:00Z", "MW0000000000A1"),
        windowRef("route", "RT0000000000DB", "Databases", "2026-12-09T12:00:00Z", "MW0000000000A2"),
      ])?.toISOString(),
    ).toBe("2026-12-09T12:00:00.000Z");
  });

  test("holds the windows of Teams, and of Integrations, until the first Team or Integration no window covers", () => {
    expect(
      keptBackUntil([
        PAYMENTS("2026-12-09T14:00:00Z"),
        SEARCH("2026-12-09T15:00:00Z"),
      ])?.toISOString(),
    ).toBe("2026-12-09T14:00:00.000Z");
    // payments has a second, later window: it stays covered until 17:00, and search until 15:00.
    expect(
      keptBackUntil([
        PAYMENTS("2026-12-09T14:00:00Z"),
        windowRef("team", "TM0000000000PA", "payments", "2026-12-09T17:00:00Z", "MW0000000000B2"),
        SEARCH("2026-12-09T15:00:00Z"),
      ])?.toISOString(),
    ).toBe("2026-12-09T15:00:00.000Z");
    expect(
      keptBackUntil([
        windowRef("integration", "NT0000000000AM", "am-prod", "2026-12-09T13:00:00Z"),
        windowRef("integration", "NT0000000000LB", "am-lab", "2026-12-09T12:00:00Z"),
      ])?.toISOString(),
    ).toBe("2026-12-09T12:00:00.000Z");
  });

  test("takes the latest of the rules that hold", () => {
    expect(
      keptBackUntil([
        windowRef("route", "RT0000000000DB", "Databases", "2026-12-09T11:00:00Z"),
        PAYMENTS("2026-12-09T14:00:00Z"),
        windowRef("integration", "NT0000000000AM", "am-prod", "2026-12-09T13:00:00Z"),
      ])?.toISOString(),
    ).toBe("2026-12-09T14:00:00.000Z");
  });
});

describe("KeptBackBanner", () => {
  test("names the window's object with a link to its page and its end today", async () => {
    await renderIn(
      <KeptBackBanner group={alertGroup({ kept_back: true, maintenance_windows: [PAYMENTS()] })} />,
    );
    await expect
      .element(banner())
      .toHaveTextContent(
        "Kept back by the Maintenance window of payments until 11:30: nothing is delivered and no Escalation chain runs.",
      );
    await expect
      .element(banner().getByRole("link", { name: "payments" }))
      .toHaveAttribute("href", "/teams/TM0000000000PA");
  });

  test("links an Integration and a Route to their pages", async () => {
    await renderIn(
      <>
        <KeptBackBanner
          group={alertGroup({
            kept_back: true,
            maintenance_windows: [
              windowRef("integration", "NT0000000000AM", "am-prod", "2026-12-09T13:00:00Z"),
            ],
          })}
        />
        <KeptBackBanner
          group={alertGroup({
            kept_back: true,
            maintenance_windows: [
              windowRef("route", "RT0000000000DB", "Databases", "2026-12-09T13:00:00Z"),
            ],
          })}
        />
      </>,
    );
    await expect
      .element(page.getByRole("link", { name: "am-prod" }))
      .toHaveAttribute("href", "/integrations/NT0000000000AM");
    await expect
      .element(page.getByRole("link", { name: "Databases" }))
      .toHaveAttribute("href", "/routes/RT0000000000DB");
  });

  test("shows nothing while the Alert Group is not kept back", async () => {
    await renderIn(
      <>
        <p>page</p>
        <KeptBackBanner group={alertGroup({ kept_back: false, maintenance_windows: [] })} />
      </>,
    );
    await expect.element(page.getByText("page")).toBeVisible();
    await expect.element(banner()).not.toBeInTheDocument();
  });

  test("names several windows together in the plural, with the end of the rules and its date on another day", async () => {
    await renderIn(
      <KeptBackBanner
        group={alertGroup({
          kept_back: true,
          maintenance_windows: [PAYMENTS("2026-12-10T07:00:00Z"), SEARCH("2026-12-10T09:00:00Z")],
        })}
      />,
    );
    await expect
      .element(banner())
      .toHaveTextContent(
        "Kept back by the Maintenance windows of payments and search until Thu, Dec 10, 08:00: nothing is delivered and no Escalation chain runs.",
      );
    expect(banner().getByRole("link").elements()).toHaveLength(2);
  });

  test("shows a name with markup as text, and the name alone without the Permission to read the object", async () => {
    const alerted = vi.spyOn(window, "alert").mockImplementation(() => {});
    await renderIn(
      <KeptBackBanner
        group={alertGroup({
          kept_back: true,
          maintenance_windows: [
            windowRef(
              "team",
              "TM0000000000XS",
              "<img src=x onerror=alert(1)> {{time}}",
              NOW.toISOString(),
            ),
          ],
        })}
      />,
      [],
    );
    await expect
      .element(banner())
      .toHaveTextContent(
        "Kept back by the Maintenance window of <img src=x onerror=alert(1)> {{time}} until 11:00: nothing is delivered and no Escalation chain runs.",
      );
    expect(banner().getByRole("link").elements()).toHaveLength(0);
    expect(document.querySelector("[data-testid=kept-back-banner] img")).toBeNull();
    expect(alerted).not.toHaveBeenCalled();
  });

  test("reads in Russian, one window and several", async () => {
    await i18n.changeLanguage("ru");
    const screen = await renderIn(
      <KeptBackBanner group={alertGroup({ kept_back: true, maintenance_windows: [PAYMENTS()] })} />,
    );
    await expect
      .element(banner())
      .toHaveTextContent(
        "Удержано окном обслуживания payments до 11:30: ничего не доставляется, цепочки эскалации не работают.",
      );
    await screen.unmount();
    await renderIn(
      <KeptBackBanner
        group={alertGroup({ kept_back: true, maintenance_windows: [PAYMENTS(), SEARCH()] })}
      />,
    );
    await expect
      .element(banner())
      .toHaveTextContent(
        "Удержано окнами обслуживания payments и search до 11:30: ничего не доставляется, цепочки эскалации не работают.",
      );
  });

  // Russian plural rules take 21, 31… as one: the number of windows, not those rules, chooses "окном" or "окнами".
  test.each([
    { lang: "en", count: 1, words: "the Maintenance window of" },
    { lang: "en", count: 2, words: "the Maintenance windows of" },
    { lang: "en", count: 21, words: "the Maintenance windows of" },
    { lang: "ru", count: 1, words: "Удержано окном обслуживания" },
    { lang: "ru", count: 2, words: "Удержано окнами обслуживания" },
    { lang: "ru", count: 21, words: "Удержано окнами обслуживания" },
  ])("names $count windows of one Route in $lang: $words", async ({ lang, count, words }) => {
    await i18n.changeLanguage(lang);
    const windows = Array.from({ length: count }, (_, i) =>
      windowRef(
        "route",
        "RT0000000000DB",
        "Databases",
        "2026-12-09T13:00:00Z",
        `MW000000000${String(i).padStart(3, "0")}`,
      ),
    );
    await renderIn(
      <KeptBackBanner group={alertGroup({ kept_back: true, maintenance_windows: windows })} />,
    );
    await expect.element(banner()).toMatchTextContent(words);
    await expect.element(banner()).toMatchTextContent("Databases");
    expect(banner().getByRole("link").elements()).toHaveLength(1);
  });
});

describe("KeptBackBadge", () => {
  test("says Kept back, and Удержано in Russian", async () => {
    await renderIn(<KeptBackBadge />);
    const badge = page.getByTestId("kept-back-badge");
    await expect.element(badge).toHaveTextContent("Kept back");
    await i18n.changeLanguage("ru");
    await expect.element(badge).toHaveTextContent("Удержано");
  });
});

describe("Commands of a kept-back Alert Group", () => {
  test("stay enabled: people act on it as usual", async () => {
    await renderIn(
      <CommandButtons
        group={alertGroup({
          kept_back: true,
          maintenance_windows: [PAYMENTS()],
          allowed_commands: ["acknowledge", "resolve", "snooze"],
        })}
      />,
    );
    for (const name of ["Acknowledge", "Resolve"]) {
      await expect.element(page.getByRole("button", { name, exact: true })).toBeEnabled();
    }
  });
});

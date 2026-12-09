// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The page of a main Alert Group in a real browser, against a stubbed API (C-37.FR-12, C-09.FR-14): the section
// "Attached Alert Groups" reads them all at once with attached_to and lists each with its number and title linked, its
// Route, its status, its firing and total Alerts and "Detach" where allowed_commands offers it, which detaches that one;
// a main Alert Group without attached ones has no section and reads nothing. Its Alerts section lists its own Alerts
// first and then those of each attached Alert Group under its number and title. In English and in Russian.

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

import type { AlertGroup, AlertGroupAlert, Session } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { attachedAlertGroup, mainAlertGroup } from "../test/fixtures/alert-groups";
import { AlertGroupAlerts, alertRuns } from "./alert-group-alerts";
import { AttachedAlertGroups } from "./attached-alert-groups";

const ATTACHED = [
  attachedAlertGroup({
    status: "acknowledged",
    owner: { id: "SR0000000IVAN", name: "Ivan Petrov", login: "ivan", deactivated: false },
    firing_alert_count: 1,
    resolved_alert_count: 1,
  }),
  attachedAlertGroup({
    id: "AG000000001290",
    number: 1290,
    title: "PaymentsErrorRate",
    status: "acknowledged",
    allowed_commands: ["add_note"],
    firing_alert_count: 3,
  }),
];

function alert(fingerprint: string, alertname: string, group: AlertGroupAlert["alert_group"]) {
  return {
    fingerprint,
    alert_group: group,
    labels: { alertname },
    state: "firing" as const,
    starts_at: "2026-10-12T09:00:00Z",
    last_seen_at: "2026-10-12T09:05:00Z",
    alertmanager_groups: [],
    teams: [],
  } satisfies AlertGroupAlert;
}

const REF_1288 = { id: "AG000000001288", number: 1288, title: "CheckoutLatencyHigh" };

const ALERTS: AlertGroupAlert[] = [
  alert("own1", "PostgresPrimaryDown", null),
  alert("a1", "CheckoutLatencyHigh", REF_1288),
  alert("a2", "CheckoutLatencyHighP99", REF_1288),
];

let reads: URL[] = [];
let posts: string[] = [];
/** The Alert Groups the read of the section answers; pending leaves it unanswered. */
let listed: AlertGroup[] | "pending" = ATTACHED;

function json(body: unknown): Promise<Response> {
  return Promise.resolve(
    new Response(JSON.stringify(body), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    }),
  );
}

beforeEach(async () => {
  reads = [];
  posts = [];
  listed = ATTACHED;
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    if ((init?.method ?? "GET").toUpperCase() === "POST") {
      posts.push(url.pathname);
      return json({
        outcome: "done",
        alert_group: { ...ATTACHED[0], attached_to: null, allowed_commands: ["attach"] },
      });
    }
    reads.push(url);
    if (url.pathname.endsWith("/alerts")) {
      return json({ items: ALERTS, next_cursor: null });
    }
    return listed === "pending"
      ? new Promise<Response>(() => {})
      : json({ items: listed, next_cursor: null });
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

const SESSION: SessionRead = {
  session: {
    state: "active",
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the section reads only the Permissions
    user: { id: "US0000000000ME", name: "Me" } as Session["user"],
    csrf_token: "csrf",
    expires_at: "2026-10-13T09:00:00Z",
    idle_expires_at: "2026-10-13T09:00:00Z",
    docs_version: "latest",
    method: "local",
    permissions: ["routes:read", "alert-groups:attach"],
  },
  ended: false,
};

async function renderRouted(node: ReactNode) {
  const rootRoute = createRootRoute({ component: () => node });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(SESSION_QUERY_KEY, SESSION);
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const rows = () => page.getByTestId("attached-alert-group");

describe("AttachedAlertGroups", () => {
  test("lists each attached Alert Group with its Route, status and Alerts, and Detach where it is offered", async () => {
    await renderRouted(<AttachedAlertGroups group={mainAlertGroup({ attached_count: 2 })} />);
    const section = page.getByTestId("attached-alert-groups");
    await expect
      .element(section.getByRole("heading", { name: "Attached Alert Groups" }))
      .toBeVisible();
    await expect.poll(() => rows().elements().length).toBe(2);
    const read = reads.find((u) => u.pathname === "/api/v1/alert-groups");
    expect(read?.searchParams.get("attached_to")).toBe("AG000000001287");
    expect(read?.searchParams.get("limit")).toBe("100");

    const first = rows().first();
    await expect
      .element(first.getByRole("link", { name: "#1288 CheckoutLatencyHigh" }))
      .toHaveAttribute("href", "/alert-groups/AG000000001288");
    await expect.element(first.getByTestId("attached-route")).toHaveTextContent("payments");
    await expect.element(first.getByTestId("alert-group-status")).toHaveTextContent("Acknowledged");
    await expect.element(first.getByTestId("attached-alerts")).toHaveTextContent("1 of 2 firing");
    // #1290 offers no Detach here.
    expect(rows().nth(1).getByRole("button").elements()).toHaveLength(0);

    await first.getByRole("button", { name: "Detach #1288" }).click();
    await vi.waitFor(() => expect(posts).toEqual(["/api/v1/alert-groups/AG000000001288/detach"]));
    // The section is read again with the main Alert Group.
    await vi.waitFor(() =>
      expect(reads.filter((u) => u.pathname === "/api/v1/alert-groups").length).toBeGreaterThan(1),
    );
  });

  test("has no section and reads nothing while none is attached", async () => {
    await renderRouted(
      <div data-testid="page">
        <AttachedAlertGroups group={mainAlertGroup({ attached_count: 0 })} />
      </div>,
    );
    await expect.element(page.getByTestId("page")).toBeInTheDocument();
    expect(page.getByTestId("attached-alert-groups").query()).toBeNull();
    expect(reads).toHaveLength(0);
  });

  test("says Loading… only while the read is under way, and shows nothing once it found none for a stale count", async () => {
    listed = "pending";
    const { unmount } = await renderRouted(
      <AttachedAlertGroups group={mainAlertGroup({ attached_count: 1 })} />,
    );
    await expect
      .element(page.getByTestId("attached-alert-groups").getByRole("status"))
      .toHaveTextContent("Loading…");
    await unmount();

    listed = [];
    await renderRouted(
      <div data-testid="page">
        <AttachedAlertGroups group={mainAlertGroup({ attached_count: 1 })} />
      </div>,
    );
    await expect
      .poll(() => reads.filter((u) => u.pathname === "/api/v1/alert-groups").length)
      .toBe(2);
    await expect.element(page.getByTestId("page")).toBeInTheDocument();
    await expect.poll(() => page.getByTestId("attached-alert-groups").query()).toBeNull();
  });

  test("speaks Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderRouted(<AttachedAlertGroups group={mainAlertGroup({ attached_count: 2 })} />);
    await expect
      .element(page.getByRole("heading", { name: "Присоединённые группы алертов" }))
      .toBeVisible();
    await expect
      .element(rows().first().getByRole("button", { name: "Отсоединить #1288" }))
      .toHaveTextContent("Отсоединить");
    await expect
      .element(rows().first().getByTestId("attached-alerts"))
      .toHaveTextContent("горит 1 из 2");
  });
});

describe("AlertGroupAlerts of a main Alert Group", () => {
  test("splits the Alerts where the Alert Group they belong to changes", () => {
    const runs = alertRuns(ALERTS);
    expect(runs.map((r) => [r.attached?.number ?? null, r.alerts.length])).toEqual([
      [null, 1],
      [1288, 2],
    ]);
  });

  test("lists its own Alerts first and then those of each attached Alert Group under its number", async () => {
    await renderRouted(<AlertGroupAlerts alertGroupId="AG000000001287" />);
    const own = page.getByRole("list", { name: "Alerts", exact: true });
    await expect.element(own).toBeVisible();
    expect(own.getByTestId("alert").elements()).toHaveLength(1);
    const attached = page.getByTestId("attached-alerts");
    await expect
      .element(attached.getByRole("heading", { name: "#1288 CheckoutLatencyHigh" }))
      .toBeVisible();
    await expect
      .element(attached.getByRole("link", { name: "#1288 CheckoutLatencyHigh" }))
      .toHaveAttribute("href", "/alert-groups/AG000000001288");
    expect(
      attached.getByRole("list", { name: "Alerts of #1288" }).getByTestId("alert").elements(),
    ).toHaveLength(2);
    // Own first, then the attached one's, in the order of the API.
    const labels = page
      .getByTestId("alert")
      .elements()
      .map((e) => e.querySelector('[data-testid="alert-label"]')?.textContent);
    expect(labels).toEqual([
      "alertname=PostgresPrimaryDown",
      "alertname=CheckoutLatencyHigh",
      "alertname=CheckoutLatencyHighP99",
    ]);
  });
});

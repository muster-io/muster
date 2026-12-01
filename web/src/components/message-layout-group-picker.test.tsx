// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Alert Group picker of the message layout editor's preview in a real browser (C-38.FR-11, AC-7): the open Alert
// Groups first, then the resolved ones, each newest first and with its number, title, status and Alerts, from two
// calls of listAlertGroups filtered by the Route — the resolved ones with `from` at `retention.alert_details` — cut
// at 20; the first offered is shown; "Find by number" finds an Alert Group of any Route, and a number whose details
// are removed says so and leaves the preview as it was; a Route with no Alert Group shows the example, marked
// "Example", until one is found by number — in English and Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { AlertGroup } from "../api/gen/model";
import i18n from "../i18n";
import { alertGroup } from "../test/fixtures/alert-groups";
import { LAYOUT_ROUTE_ID, openGroups, resolvedGroups } from "../test/fixtures/message-layout";
import { problem, reply } from "../test/fixtures/schedules";
import {
  MessageLayoutGroupPicker,
  PREVIEW_GROUPS,
  detailsFrom,
  keepsDetails,
  numberOf,
  offeredGroups,
  useGroupPicker,
} from "./message-layout-group-picker";

const DAY = 24 * 60 * 60 * 1000;

interface Server {
  open: AlertGroup[];
  resolved: AlertGroup[];
  /** Every Alert Group of the Organization, which a number finds whatever its Route. */
  all: AlertGroup[];
  calls: URLSearchParams[];
  /** The list of the open Alert Groups answers 503. */
  failOpen: boolean;
  /** The list of the resolved Alert Groups answers 500. */
  failResolved: boolean;
  /** The read of the Organization never answers. */
  organizationWaits: boolean;
  /** Releases the answer to the next lookup by number; it answers at once without one. */
  holdFind: Promise<void> | null;
}

let server: Server;

/** #1350 of another Route, which "Find by number" finds. */
const OTHER = alertGroup({
  id: "AG000000001350",
  number: 1350,
  title: "PaymentsLatencyHigh",
  status: "firing",
  route: { id: "RT0000000000PY", name: "Payments" },
  firing_alert_count: 4,
  resolved_alert_count: 0,
});

/** #1100, resolved long ago: retention removed its details. */
const REMOVED = alertGroup({
  id: "AG000000001100",
  number: 1100,
  title: "OldOutage",
  status: "resolved",
  resolved_at: "2026-06-01T00:00:00Z",
  details_removed: true,
});

beforeEach(async () => {
  await i18n.changeLanguage("en");
  server = {
    open: openGroups(),
    resolved: resolvedGroups(),
    all: [...openGroups(), ...resolvedGroups(), OTHER, REMOVED],
    calls: [],
    failOpen: false,
    failResolved: false,
    organizationWaits: false,
    holdFind: null,
  };
  vi.spyOn(window, "fetch").mockImplementation(async (input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    if (url.pathname === "/api/v1/organization") {
      if (server.organizationWaits) {
        return new Promise<Response>(() => {});
      }
      return reply(200, { retention: { alert_details_days: 90 } });
    }
    if (url.pathname === "/api/v1/alert-groups") {
      server.calls.push(url.searchParams);
      const number = url.searchParams.get("number");
      const resolved = url.searchParams.getAll("status").includes("resolved");
      if (number === null && !resolved && server.failOpen) {
        return reply(503, problem(503, { title: "The database is not reachable." }));
      }
      if (number === null && resolved && server.failResolved) {
        return reply(500, problem(500, { title: "Internal error." }));
      }
      if (number !== null && server.holdFind !== null) {
        await server.holdFind;
      }
      const items =
        number !== null
          ? server.all.filter((g) => g.number === Number(number))
          : resolved
            ? server.resolved
            : server.open;
      return reply(200, { items, next_cursor: null });
    }
    return reply(404, { status: 404 });
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

function Harness() {
  const picker = useGroupPicker(LAYOUT_ROUTE_ID);
  const source = picker.source;
  return (
    <>
      <h2 id="picker-title">Preview on real Alert Groups</h2>
      <MessageLayoutGroupPicker id="picker" labelledBy="picker-title" picker={picker} />
      <output data-testid="source">
        {source === null ? "" : source.kind === "example" ? "example" : source.id}
      </output>
    </>
  );
}

async function renderPicker() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <Harness />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const select = () => page.getByRole("combobox", { name: "Preview on real Alert Groups" });
const options = () =>
  Array.from(select().element().querySelectorAll("option"), (o) => o.textContent ?? "");
const source = () => page.getByTestId("source").element().textContent;

/** Alert Groups numbered from start, firing or resolved yesterday. */
const many = (n: number, status: "firing" | "resolved", start: number) =>
  Array.from({ length: n }, (_, i) =>
    alertGroup({
      id: `AG${String(start + i).padStart(12, "0")}`,
      number: start + i,
      status,
      resolved_at: status === "resolved" ? "2026-11-30T00:00:00Z" : null,
    }),
  );

describe("offeredGroups", () => {
  const from = detailsFrom(90, Date.parse("2026-12-01T12:00:00Z"));

  test("puts the open ones first, then the resolved ones, and cuts at 20", () => {
    const open = many(15, "firing", 1);
    const resolved = many(10, "resolved", 100);
    const offered = offeredGroups(open, resolved, from);
    expect(PREVIEW_GROUPS).toBe(20);
    expect(offered.map((g) => g.number)).toEqual([
      ...open.map((g) => g.number),
      100,
      101,
      102,
      103,
      104,
    ]);
  });

  test("leaves out an Alert Group whose details are gone, past the bound or refused since, and each once", () => {
    const kept = alertGroup({ id: "AG000000000001", status: "resolved", resolved_at: from });
    const before = alertGroup({
      id: "AG000000000002",
      status: "resolved",
      resolved_at: new Date(Date.parse(from) - 1000).toISOString(),
    });
    const removed = alertGroup({ id: "AG000000000003", details_removed: true, status: "resolved" });
    const refused = alertGroup({ id: "AG000000000004" });
    const open = alertGroup({ id: "AG000000000005" });
    expect(
      offeredGroups(
        [open, refused, open],
        [kept, before, removed],
        from,
        new Set([refused.id]),
      ).map((g) => g.id),
    ).toEqual([open.id, kept.id]);
    expect(keepsDetails(before, from)).toBe(false);
    expect(keepsDetails(before, undefined)).toBe(true);
  });

  test("counts the bound back from now by retention.alert_details", () => {
    expect(detailsFrom(90, Date.parse("2026-12-01T12:00:00Z"))).toBe("2026-09-02T12:00:00.000Z");
  });
});

describe("numberOf", () => {
  test("reads #N or N and refuses anything else", () => {
    expect(numberOf("#1287")).toBe(1287);
    expect(numberOf(" 12 ")).toBe(12);
    for (const text of ["", "0", "-3", "1.5", "abc", "#"]) {
      expect(numberOf(text)).toBeNaN();
    }
  });
});

describe("the picker", () => {
  test("offers the open Alert Groups, then the resolved ones, and shows the first", async () => {
    await renderPicker();
    await expect.poll(source).toBe("AG000000001290");
    expect(options()).toEqual([
      "#1290 NodeDiskPressure · Acknowledged · 12 Alerts",
      "#1287 KubernetesContainerOOMKilled · Firing · 3 Alerts",
      "#1201 CertificateExpiring · Resolved · 1 Alert",
    ]);
    await expect.element(select()).toHaveValue("AG000000001290");
    // Two calls filtered by the Route: the open statuses, then the resolved ones within retention.alert_details.
    const [open, resolved] = [
      server.calls.find((c) => !c.getAll("status").includes("resolved")),
      server.calls.find((c) => c.getAll("status").includes("resolved")),
    ];
    expect(open?.getAll("route")).toEqual([LAYOUT_ROUTE_ID]);
    expect(open?.getAll("status")).toEqual(["firing", "acknowledged", "snoozed"]);
    expect(open?.get("sort")).toBe("-started_at");
    expect(open?.get("limit")).toBe("20");
    expect(open?.get("from")).toBeNull();
    expect(resolved?.getAll("route")).toEqual([LAYOUT_ROUTE_ID]);
    expect(resolved?.getAll("status")).toEqual(["resolved"]);
    expect(resolved?.get("limit")).toBe("20");
    const from = Date.parse(resolved?.get("from") ?? "");
    expect(Math.abs(Date.now() - 90 * DAY - from)).toBeLessThan(60_000);

    await userEvent.selectOptions(select(), "AG000000001201");
    await expect.poll(source).toBe("AG000000001201");
  });

  test("finds an Alert Group of another Route by number and keeps its own number and title", async () => {
    await renderPicker();
    await expect.poll(source).toBe("AG000000001290");
    await userEvent.fill(page.getByLabelText("Alert Group number"), "#1350");
    await page.getByRole("button", { name: "Find by number" }).click();
    await expect.poll(source).toBe("AG000000001350");
    expect(options()).toContain("#1350 PaymentsLatencyHigh · Firing · 4 Alerts");
    await expect.element(select()).toHaveValue("AG000000001350");
    // The number of any Route: no Route filter.
    const call = server.calls.find((c) => c.get("number") === "1350");
    expect(call?.getAll("route")).toEqual([]);
    expect(call?.getAll("status")).toEqual(["firing", "acknowledged", "snoozed", "resolved"]);

    // A number of this Route's offer is chosen among them, without a second entry.
    await userEvent.fill(page.getByLabelText("Alert Group number"), "1287");
    await page.getByRole("button", { name: "Find by number" }).click();
    await expect.poll(source).toBe("AG000000001287");
    expect(options().filter((o) => o.startsWith("#1287 "))).toHaveLength(1);
  });

  test("a number whose details are removed, or that names none, says so and keeps the preview", async () => {
    await renderPicker();
    await userEvent.selectOptions(select(), "AG000000001287");
    await expect.poll(source).toBe("AG000000001287");
    for (const number of ["1100", "9999"]) {
      await userEvent.fill(page.getByLabelText("Alert Group number"), number);
      await page.getByRole("button", { name: "Find by number" }).click();
      await expect
        .element(page.getByTestId("layout-find-message"))
        .toHaveTextContent("No Alert Group with this number keeps its details");
      expect(source()).toBe("AG000000001287");
      expect(options()).toHaveLength(3);
    }
    // A number not typed in full is not looked up.
    await userEvent.fill(page.getByLabelText("Alert Group number"), "12a");
    await expect.element(page.getByRole("button", { name: "Find by number" })).toBeDisabled();
  });

  test("a Route with no Alert Group shows the example, marked Example, until one is found by number", async () => {
    server.open = [];
    server.resolved = [];
    await renderPicker();
    await expect.poll(source).toBe("example");
    expect(options()).toEqual(["Example"]);
    await userEvent.fill(page.getByLabelText("Alert Group number"), "1350");
    await page.getByRole("button", { name: "Find by number" }).click();
    await expect.poll(source).toBe("AG000000001350");
    expect(options()).toEqual(["Example", "#1350 PaymentsLatencyHigh · Firing · 4 Alerts"]);
  });

  test("leaves out a resolved Alert Group that the list returns with its details removed", async () => {
    server.resolved = [...resolvedGroups(), REMOVED];
    await renderPicker();
    await expect.poll(source).toBe("AG000000001290");
    expect(options().some((o) => o.includes("OldOutage"))).toBe(false);
  });

  test("a list that cannot be read says why and offers no example in its place", async () => {
    server.failOpen = true;
    server.resolved = [];
    await renderPicker();
    await expect
      .element(page.getByTestId("layout-group-error"))
      .toHaveTextContent("Something went wrong. Try again.");
    expect(options()).toEqual([]);
    expect(source()).toBe("");
    await expect.element(select()).toBeDisabled();
    // "Find by number" still finds one, which the preview then shows.
    await userEvent.fill(page.getByLabelText("Alert Group number"), "1350");
    await page.getByRole("button", { name: "Find by number" }).click();
    await expect.poll(source).toBe("AG000000001350");
  });

  test("a failed resolved list keeps the open ones offered and says why", async () => {
    server.failResolved = true;
    await renderPicker();
    await expect.poll(source).toBe("AG000000001290");
    expect(options()).toHaveLength(2);
    await expect.element(page.getByTestId("layout-group-error")).toBeVisible();
  });

  test("a choice made while Find by number waits wins over its answer", async () => {
    let release: (() => void) | undefined;
    server.holdFind = new Promise<void>((resolve) => {
      release = resolve;
    });
    await renderPicker();
    await expect.poll(source).toBe("AG000000001290");
    await userEvent.fill(page.getByLabelText("Alert Group number"), "1350");
    await page.getByRole("button", { name: "Find by number" }).click();
    await userEvent.selectOptions(select(), "AG000000001201");
    release?.();
    await expect.poll(() => server.calls.some((c) => c.get("number") === "1350")).toBe(true);
    await new Promise((r) => setTimeout(r, 200));
    expect(source()).toBe("AG000000001201");
    expect(options().some((o) => o.includes("PaymentsLatencyHigh"))).toBe(false);
  });

  test("Find by number waits until the retention that bounds it is read", async () => {
    server.organizationWaits = true;
    await renderPicker();
    await userEvent.fill(page.getByLabelText("Alert Group number"), "1350");
    await expect.element(page.getByRole("button", { name: "Find by number" })).toBeDisabled();
  });

  test("in Russian, with Russian plurals", async () => {
    await i18n.changeLanguage("ru");
    await renderPicker();
    await expect.poll(source).toBe("AG000000001290");
    expect(options()).toEqual([
      "#1290 NodeDiskPressure · Подтверждена · 12 алертов",
      "#1287 KubernetesContainerOOMKilled · Горит · 3 алерта",
      "#1201 CertificateExpiring · Закрыта · 1 алерт",
    ]);
    await expect.element(page.getByRole("button", { name: "Найти по номеру" })).toBeVisible();
    await userEvent.fill(page.getByLabelText("Номер группы алертов"), "1100");
    await page.getByRole("button", { name: "Найти по номеру" }).click();
    await expect
      .element(page.getByTestId("layout-find-message"))
      .toHaveTextContent("Ни у одной группы алертов с этим номером не сохранились подробности");
  });
});

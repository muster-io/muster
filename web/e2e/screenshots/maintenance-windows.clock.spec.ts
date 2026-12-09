// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The screenshots of "Maintenance windows" (docs/concepts/maintenance-windows.md), all in
// docs/assets/screenshots/concepts/maintenance-windows/. As a clock spec it runs alone, on a muster dev of its own: it
// turns the demo Integration's Heartbeat off, so that moving the development clock loses nothing, and makes through the
// API the Team payments, the Integration am-prod with its fake receiver, the Route payments for the Alerts of payments
// and the Service account ci with the Role Responder and a token. It then moves the development clock to the next
// 09:40 in Berlin, so that the times the images show are the same in every run: the token of ci plans a window on the
// Team payments from 09:45 to 11:45 for the deploy of payments-api 2.14, as a pipeline would, and the Admin plans one
// for the next Saturday 02:00–04:00. The clock passes 09:45 and the window starts; the fake Alertmanager sends
// PaymentsAPIDown of payments, started at that business time, whose Alert Group the window keeps back. The Admin, whose
// browser follows the business clock, reads the Team page of payments with its banner and its section, and the page of
// the Alert Group with its banner. The times the images show keep their distance from 09:40, and the date of the
// planned window shows as that of the Saturday after the fixed Wednesday of the shots.

import { expect, request, type APIRequestContext } from "@playwright/test";

import {
  adminApi,
  advance,
  alertGroupOf,
  alignBrowserClock,
  APP,
  createRoute,
  devClockOffset,
  ensureTeam,
  fakeIntegration,
  fam,
  notify,
  signInAdmin,
} from "../support";
import { capture, test } from "./capture";

const DOCS = "concepts/maintenance-windows";
const ZONE = "Europe/Berlin";
const INTEGRATION = "am-prod";
const ALERT = {
  alertname: "PaymentsAPIDown",
  team: "payments",
  service: "payments-api",
  severity: "critical",
  cluster: "prod",
};
const MINUTE = 60_000;
/** The planned window as the shots show it, on the Saturday after their Wednesday, October 14, 2026. */
const PLANNED_SPAN = "Sat, Oct 17, 02:00 – 04:00";

test.describe.configure({ mode: "serial" });

let teamId = "";
let integrationId = "";
/** The token of the Service account ci. */
let ci: APIRequestContext | undefined;
/** The business time of 09:40, where the clock is moved: the times of the images keep their distance from it. */
let reference = 0;

/** The wall clock of Berlin at an instant. */
function berlin(at: number): {
  year: number;
  month: number;
  day: number;
  hour: number;
  minute: number;
  weekday: number;
} {
  const p = Object.fromEntries(
    new Intl.DateTimeFormat("en-US", {
      timeZone: ZONE,
      year: "numeric",
      month: "numeric",
      day: "numeric",
      hour: "numeric",
      minute: "numeric",
      second: "numeric",
      hourCycle: "h23",
      weekday: "short",
    })
      .formatToParts(at)
      .map((x) => [x.type, x.value]),
  );
  return {
    year: Number(p.year),
    month: Number(p.month),
    day: Number(p.day),
    hour: Number(p.hour),
    minute: Number(p.minute),
    weekday: ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].indexOf(String(p.weekday)),
  };
}

/** The instant of a time on the wall clock of Berlin; the day may run past the end of its month. */
function inBerlin(year: number, month: number, day: number, hour: number, minute: number): number {
  const guess = Date.UTC(year, month - 1, day, hour, minute);
  const wall = berlin(guess);
  const offset = Date.UTC(wall.year, wall.month - 1, wall.day, wall.hour, wall.minute) - guess;
  return guess - offset;
}

/** The next 09:40 in Berlin at least two minutes after now. */
function nextMorning(now: number): number {
  const today = berlin(now);
  const at = inBerlin(today.year, today.month, today.day, 9, 40);
  return at > now + 2 * MINUTE ? at : inBerlin(today.year, today.month, today.day + 1, 9, 40);
}

/** The next Saturday 02:00 to 04:00 in Berlin after the instant. */
function nextSaturday(at: number): { start: number; end: number } {
  const day = berlin(at);
  const ahead = (6 - day.weekday + 7) % 7 || 7;
  return {
    start: inBerlin(day.year, day.month, day.day + ahead, 2, 0),
    end: inBerlin(day.year, day.month, day.day + ahead, 4, 0),
  };
}

/** The body of a window on the Team payments. */
function windowBody(start: number, end: number, reason: string) {
  return {
    object: { type: "team", id: teamId },
    start: new Date(start).toISOString(),
    end: new Date(end).toISOString(),
    reason,
  };
}

test.beforeAll(async () => {
  test.setTimeout(180_000);
  const admin = await adminApi();
  try {
    // The demo Heartbeat off, so that no move of the clock makes it lost.
    const demo = await admin.call<{ items: { id: string; name: string }[] }>(
      "GET",
      "/api/v1/integrations?limit=500",
    );
    for (const i of demo.items.filter((x) => x.name === "dev-alertmanager")) {
      const current = await admin.call<{
        name: string;
        description?: string;
        connection_mode: string;
        static_labels: Record<string, string>;
        duplicate_window_seconds: number;
        etag: string;
      }>("GET", `/api/v1/integrations/${i.id}`);
      await admin.call(
        "PUT",
        `/api/v1/integrations/${i.id}`,
        {
          name: current.name,
          description: current.description ?? "",
          connection_mode: current.connection_mode,
          static_labels: current.static_labels,
          duplicate_window_seconds: current.duplicate_window_seconds,
          heartbeat: { enabled: false },
        },
        { "If-Match": current.etag },
      );
    }
    teamId = await ensureTeam(admin, "payments");
    // The Service account of the pipeline, whose token opens the window as From CI shows.
    const account = await admin.call<{ id: string }>("POST", "/api/v1/service-accounts", {
      name: "ci",
      role: "responder",
    });
    const token = await admin.call<{ value: string }>(
      "POST",
      `/api/v1/service-accounts/${account.id}/tokens`,
      { name: "pipeline" },
    );
    ci = await request.newContext({
      baseURL: APP,
      extraHTTPHeaders: { Authorization: `Bearer ${token.value}` },
    });
  } finally {
    await admin.dispose();
  }
  integrationId = await fakeIntegration(INTEGRATION);
  await createRoute("payments", "payments", ["alertname", "cluster"]);
});

test.afterAll(async () => {
  await ci?.dispose();
});

test("a window on the Team payments, its banner and an Alert Group it keeps back", async ({
  page,
}) => {
  test.setTimeout(240_000);
  const now = Date.now() + (await devClockOffset()) * 1000;
  reference = nextMorning(now);
  await advance(Math.ceil((reference - now) / 1000));

  // The pipeline's window from 09:45 to 11:45, and the Admin's for Saturday night.
  if (ci === undefined) {
    throw new Error("no token of the Service account ci");
  }
  const res = await ci.post("/api/v1/maintenance-windows", {
    data: windowBody(
      reference + 5 * MINUTE,
      reference + 125 * MINUTE,
      "Deploy of payments-api 2.14",
    ),
  });
  expect(res.status(), await res.text()).toBe(201);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the window as the API reads it
  const deploy = ((await res.json()) as { id: string }).id;
  const admin = await adminApi();
  try {
    const saturday = nextSaturday(reference);
    await admin.call(
      "POST",
      "/api/v1/maintenance-windows",
      windowBody(saturday.start, saturday.end, "Upgrade of the payments database"),
    );

    // The clock passes 09:45: the window starts, and the Team's read names it as active.
    await advance(5 * 60 + 5);
    await expect
      .poll(async () => {
        const team = await admin.call<{ maintenance?: { windows: { id: string }[] } }>(
          "GET",
          `/api/v1/teams/${teamId}`,
        );
        return team.maintenance?.windows.map((w) => w.id) ?? [];
      })
      .toEqual([deploy]);

    // PaymentsAPIDown fires during the deploy, from the business time now, and the window keeps its Alert Group back.
    const firing = new Date(Date.now() + (await devClockOffset()) * 1000).toISOString();
    await fam("PUT", "/groups/payments-api", {
      receiver: INTEGRATION,
      route: "{}",
      labels: { alertname: ALERT.alertname },
    });
    await fam("PUT", "/groups/payments-api/alerts/one", {
      labels: ALERT,
      annotations: { summary: "The payments API answers no requests" },
      starts_at: firing,
    });
    await notify(integrationId, "payments-api", { reason: "first notification" });
    const groupId = await alertGroupOf(integrationId, ALERT.alertname);
    await expect
      .poll(async () => {
        const group = await admin.call<{ kept_back: boolean }>(
          "GET",
          `/api/v1/alert-groups/${groupId}`,
        );
        return group.kept_back;
      })
      .toBe(true);

    await signInAdmin(page);
    await alignBrowserClock(page);

    // The Team page: the banner under its title and the section with the active and the planned window.
    await page.goto(`/teams/${teamId}`);
    const banner = page.getByTestId("maintenance-banner");
    await expect(banner).toHaveText(
      "In a Maintenance window until 11:45: 1 Alert Group kept back.",
    );
    const section = page.getByTestId("maintenance-windows-section");
    await expect(section.getByTestId("maintenance-window")).toHaveCount(2);
    const active = section.locator('[data-testid="maintenance-window"][data-state="active"]');
    await expect(active.getByTestId("maintenance-window-span")).toHaveText("09:45 – 11:45");
    await expect(active.getByTestId("maintenance-window-opener")).toHaveText(
      "Opened by ci (service account)",
    );
    const planned = section.locator('[data-testid="maintenance-window"][data-state="planned"]');
    await expect(planned.getByTestId("maintenance-window-span")).toHaveText(
      /^Sat, .+, 02:00 – 04:00$/,
    );
    const plannedSpan = (await planned.getByTestId("maintenance-window-span").textContent()) ?? "";
    // The page is as tall as the banner and the section need, so that both are in one image from the top.
    const box = await section.boundingBox();
    expect(box, "the box of the section").not.toBeNull();
    await page.setViewportSize({
      width: 1280,
      height: Math.max(800, Math.ceil((box?.y ?? 0) + (box?.height ?? 0)) + 32),
    });
    await capture(page, DOCS, "01-team-section", {
      waitFor: banner,
      bottom: section,
      reference,
      replace: [[plannedSpan, PLANNED_SPAN]],
    });

    // The Alert Group page: the badge and the banner that say why it is kept back.
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`/alert-groups/${groupId}`);
    const keptBack = page.getByTestId("kept-back-banner");
    await expect(keptBack).toHaveText(
      "Kept back by the Maintenance window of payments until 11:45: nothing is delivered and no Escalation chain runs.",
    );
    await expect(page.getByTestId("kept-back-badge").first()).toBeVisible();
    await capture(page, DOCS, "02-alert-group-banner", { waitFor: keptBack, reference });
  } finally {
    await admin.dispose();
  }
});

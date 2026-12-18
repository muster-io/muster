// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The screenshots of "Alert Groups" (docs/concepts/alert-groups.md) and "Statuses and commands"
// (docs/concepts/statuses-and-commands.md). As a clock spec it runs alone, last, on a muster dev of its own: it turns
// the demo Integration's Heartbeat off, so that moving the development clock loses nothing, and creates a Personal
// access token for its own API calls before the first move. The fake Alertmanager sends five alerts to the
// Integration "prod-eu", five minutes of the development clock apart, two of them to the Route "payments": HighErrorRate
// stays firing with a Note, KubePodCrashLooping is acknowledged in the web UI, DiskAlmostFull snoozed until tomorrow
// 09:00, CertificateExpiring resolved with a Note, and KubeJobFailed acknowledged and then resolved by Alertmanager, so
// that the Statistics have times to acknowledge and to resolve. Last come four Alert Groups of the product "shop" that
// alice and bob acknowledge, bob and the Service account terraform resolve, and that the Teams payments and search
// share: the images of By team and By people filter by that label. After each move of the clock the Admin signs in again.
// Then the dashboard of the Home page: the Route "staging" names the chain "payments" of the Team payments and a
// Mattermost Destination; the chain Pages alice importantly — her rule a Mention and a call through the demo
// Notification gateway, her Mattermost account linked — and bob normally, who has no Account link, on two Alert Groups
// KubePodCrashLooping of the cluster staging. The first starts inside the Working hours of payments, every day all
// day; alice acknowledges it and Alertmanager resolves it. The Team's Working hours then leave out the day of the week,
// so the Pages on the second count as outside them; Alertmanager resolves it without an acknowledgement. Meanwhile the
// Alerts that still fire after the Alert Groups resolved by hand start new ones once the Grace period ends, so "Noisy
// alerts" lists their titles beside KubePodCrashLooping.
// Finally the Attach dialog and the main Alert Group: CheckoutLatencyHigh attaches to PostgresPrimaryDown.
// The times the images show keep their distance from the business time at the start, so that the real time the steps
// take does not move them; the ends of the Snooze presets are shown for that fixed start, a Wednesday 09:40.

import { expect, request, type APIRequestContext, type Page } from "@playwright/test";

import {
  adminApi,
  advance,
  Api,
  APP,
  confirmContact,
  connectionNamed,
  createChain,
  createRoute,
  devClockOffset,
  ensureGateway,
  ensureLocalUser,
  ensureTeam,
  fakeIntegration,
  fam,
  linkMattermost,
  NO_MENTIONS,
  notify,
  removeNamed,
  seedAttach,
  signInAdmin,
  TEAM_SPEC_PASSWORD,
  teamIdOf,
} from "../support";
import { capture, cardOf, nav, scrollToTop, test, type CaptureOptions } from "./capture";

const GROUPS = "concepts/alert-groups";
const COMMANDS = "concepts/statuses-and-commands";
const INTEGRATION = "prod-eu";
/** The alerts, in the order the fake Alertmanager sends them. */
const ALERTS = {
  error: {
    labels: {
      alertname: "HighErrorRate",
      service: "checkout",
      severity: "critical",
      cluster: "prod",
    },
    annotations: { summary: "Error rate of checkout is above 5 %" },
  },
  crash: {
    labels: {
      alertname: "KubePodCrashLooping",
      team: "payments",
      namespace: "payments",
      pod: "api-1",
      severity: "warning",
      cluster: "prod",
    },
    annotations: { summary: "Pod payments/api-1 is restarting" },
  },
  disk: {
    labels: { alertname: "DiskAlmostFull", instance: "db-1", severity: "warning", cluster: "prod" },
    annotations: { summary: "Disk of db-1 is 91 % full" },
  },
  cert: {
    labels: {
      alertname: "CertificateExpiring",
      domain: "shop.example.org",
      severity: "info",
      cluster: "prod",
    },
    annotations: { summary: "The certificate of shop.example.org expires in 14 days" },
  },
  job: {
    labels: {
      alertname: "KubeJobFailed",
      team: "payments",
      job_name: "invoice-export",
      severity: "warning",
      cluster: "prod",
    },
    annotations: { summary: "Job payments/invoice-export failed" },
  },
} as const;
type Name = keyof typeof ALERTS;

test.describe.configure({ mode: "serial" });

let integrationId = "";
/** The API with the Personal access token, which outlives the sessions that a move of the clock may end. */
let api: APIRequestContext | undefined;
/** The business time when the spec started: the times of the images keep their distance from it. */
let reference = 0;

/** Reads path with the Personal access token. */
async function get<T>(path: string): Promise<T> {
  const res = await api?.get(path);
  expect(res?.ok(), `GET ${path}`).toBe(true);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the resource as the API reads it
  return (await res?.json()) as T;
}

/** The Alert Group of the alert name, as the Integration's Alerts view names it. */
async function groupOf(name: Name): Promise<{ id: string; number: number }> {
  const label = encodeURIComponent(`alertname="${ALERTS[name].labels.alertname}"`);
  const body = await get<{ items: { alert_group?: { id: string; number: number } }[] }>(
    `/api/v1/integrations/${integrationId}/alerts?label=${label}`,
  );
  const group = body.items[0]?.alert_group;
  expect(group, `the Alert Group of ${name}`).toBeDefined();
  return group ?? { id: "", number: 0 };
}

/** Sends the alert name, firing or resolved, and waits until Muster processed it. */
async function send(name: Name, status: "firing" | "resolved" = "firing"): Promise<void> {
  const alert = ALERTS[name];
  await fam("PUT", `/groups/${name}`, {
    receiver: INTEGRATION,
    route: "{}",
    labels: { alertname: alert.labels.alertname },
  });
  await fam("PUT", `/groups/${name}/alerts/a`, { ...alert, status });
  await notify(integrationId, name, {
    reason: status === "firing" ? "first notification" : "some alerts resolved",
  });
}

/** An Alert Group of the product "shop" that C-09's people and Teams act on, with the extra labels. */
function shop(alertname: string, extra: Record<string, string>) {
  return {
    labels: { alertname, product: "shop", severity: "warning", cluster: "prod", ...extra },
    annotations: { summary: alertname },
  };
}

/** Runs a command of the Alert Group as a person. */
async function run(who: Api | undefined, id: string, command: string): Promise<void> {
  if (who === undefined) {
    throw new Error("no signed-in person for the command");
  }
  await who.call(
    "POST",
    `/api/v1/alert-groups/${id}/${command}`,
    command === "resolve" ? {} : undefined,
  );
}

/** Moves the development clock and signs the Admin in again, as a move can end the session. */
async function move(page: Page, minutes: number): Promise<void> {
  await advance(minutes * 60);
  await page.context().clearCookies();
  await signInAdmin(page);
}

/** Captures with the times kept at their distance from the start of the spec. */
async function shoot(
  page: Page,
  docsPage: string,
  name: string,
  options: CaptureOptions = {},
): Promise<void> {
  await capture(page, docsPage, name, { reference, ...options });
}

test.beforeAll(async () => {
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
    // A Personal access token for the spec's own API calls, made before the first move of the clock.
    const me = await admin.call<{ permissions: string[] }>("GET", "/api/v1/me");
    const token = await admin.call<{ value: string }>("POST", "/api/v1/me/personal-access-tokens", {
      name: "docs-screenshots",
      permissions: me.permissions,
    });
    api = await request.newContext({
      baseURL: APP,
      extraHTTPHeaders: { Authorization: `Bearer ${token.value}` },
    });
  } finally {
    await admin.dispose();
  }
  integrationId = await fakeIntegration(INTEGRATION);
  await createRoute("payments", "payments", ["alertname", "severity", "cluster"]);
  reference = Date.now() + (await devClockOffset()) * 1000;
});

test.afterAll(async () => {
  await api?.dispose();
});

test("Alert Groups in each status, their commands, the list and the Statistics", async ({
  page,
}) => {
  test.setTimeout(300_000);
  await signInAdmin(page);

  // Five alerts, five minutes apart.
  await send("error");
  for (const name of ["crash", "disk", "cert", "job"] as const) {
    await advance(300);
    await send(name);
  }
  await move(page, 10);

  // Commands in the web UI: a firing Alert Group, its command buttons and the Note box.
  const error = await groupOf("error");
  await page.goto(`/alert-groups/${error.id}`);
  const status = page.getByTestId("alert-group-status");
  await expect(status).toHaveText("Firing");
  const buttons = page.getByTestId("command-buttons");
  await expect(buttons.getByRole("button", { name: "Acknowledge", exact: true })).toBeVisible();
  await shoot(page, COMMANDS, "02-command-buttons", { waitFor: buttons });
  const note = page.getByTestId("note-box");
  await note
    .getByRole("textbox")
    .fill("Rollback of checkout 2.14 started; watching the error rate.");
  await scrollToTop(note);
  await shoot(page, COMMANDS, "03-note-box", {
    locator: note,
    padding: 16,
    highlight: note.getByRole("button", { name: "Add note" }),
  });
  await note.getByRole("button", { name: "Add note" }).click();
  await expect(
    page.getByTestId("note-body").getByText("Rollback of checkout 2.14 started", { exact: false }),
  ).toBeVisible();

  // KubeJobFailed is acknowledged 10 minutes after it started, KubePodCrashLooping 30 minutes after, in the web UI: the
  // Owner and the commands of an acknowledged Alert Group. Whole minutes keep the medians of the Statistics whole.
  const job = await groupOf("job");
  const acked = await api?.post(`/api/v1/alert-groups/${job.id}/acknowledge`);
  expect(acked?.ok(), "acknowledge KubeJobFailed").toBe(true);
  await move(page, 5);
  const crash = await groupOf("crash");
  await page.goto(`/alert-groups/${crash.id}`);
  await page.getByRole("button", { name: "Acknowledge", exact: true }).click();
  await expect(status).toHaveText("Acknowledged");
  await expect(page.getByTestId("alert-group-owner")).toHaveText("Owner: admin");
  await shoot(page, COMMANDS, "06-acknowledged", {
    waitFor: page.getByTestId("alert-group-owner"),
  });

  // Resolve with a Note.
  const cert = await groupOf("cert");
  await page.goto(`/alert-groups/${cert.id}`);
  await page.getByRole("button", { name: "Resolve", exact: true }).click();
  const resolve = page.getByRole("dialog", { name: `Resolve #${cert.number}` });
  await resolve.getByLabel("Add a note (optional)").fill("Renewed by cert-manager.");
  await shoot(page, COMMANDS, "05-resolve-dialog", {
    locator: resolve,
    highlight: resolve.getByRole("button", { name: "Resolve", exact: true }),
  });
  await resolve.getByRole("button", { name: "Resolve", exact: true }).click();
  await expect(status).toHaveText("Resolved");
  await move(page, 5);

  // KubeJobFailed resolves in Alertmanager.
  await send("job", "resolved");

  // Snooze: the presets, then the dialog with No end, then until tomorrow 09:00.
  const disk = await groupOf("disk");
  await page.goto(`/alert-groups/${disk.id}`);
  await page.getByRole("button", { name: "Snooze", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: `Snooze #${disk.number}` });
  const tomorrow = dialog.getByTestId("snooze-preset-end-tomorrow");
  const weekStart = dialog.getByTestId("snooze-preset-end-week_start");
  await expect(tomorrow).toHaveText(/^Ends .+, 09:00$/);
  const ends: [string, string][] = [
    [(await tomorrow.textContent()) ?? "", "Ends Oct 15, 2026, 09:00"],
    [(await weekStart.textContent()) ?? "", "Ends Oct 19, 2026, 09:00"],
  ];
  await dialog.getByTestId("snooze-choice-tomorrow").click();
  await shoot(page, COMMANDS, "01-snooze-presets", { locator: dialog, replace: ends });
  await dialog.getByText("No end", { exact: true }).click();
  await expect(dialog.getByTestId("snooze-no-end-warning")).toBeVisible();
  await shoot(page, COMMANDS, "04-snooze-dialog", { locator: dialog, replace: ends });
  await dialog.getByTestId("snooze-choice-tomorrow").click();
  await dialog.getByRole("button", { name: "Snooze", exact: true }).click();
  await expect(status).toHaveText("Snoozed");
  const until = (await page.getByTestId("alert-group-snooze").textContent()) ?? "";

  // In the web UI: the list of every status, its filters, an Alert Group page and its Timeline.
  await nav(page, "Alert Groups").click();
  await page.getByRole("tab", { name: /^All \d+$/ }).click();
  const table = page.getByRole("table", { name: "Alert Groups" });
  await expect(table.getByTestId("alert-group-status")).toHaveCount(5);
  const snoozedUntil: [string, string][] = [[until, "Snoozed until Oct 15, 2026, 09:00"]];
  await shoot(page, GROUPS, "01-list", { waitFor: table, replace: snoozedUntil });
  // The table scrolls sideways inside its box: from the Owner on, the end of a Snooze, the start and the duration. The
  // Snooze ends at tomorrow 09:00, a time that does not follow now: it shows for the fixed now of the images.
  const box = table.locator("xpath=..");
  await box.evaluate((el) => {
    const owner = [...el.querySelectorAll("th")].find((th) => th.textContent?.trim() === "Owner");
    el.scrollLeft = (owner instanceof HTMLElement ? owner.offsetLeft : el.scrollWidth) - 1;
  });
  const snoozeEnd = table.getByTestId("snooze-end").filter({ hasText: /\d/ });
  await expect(snoozeEnd).toHaveCount(1);
  const columns: [string, string][] = [
    [(await snoozeEnd.textContent()) ?? "", "Oct 15, 2026, 09:00"],
  ];
  await shoot(page, GROUPS, "02-list-columns", { locator: box, replace: columns });
  await box.evaluate((el) => {
    el.scrollLeft = 0;
  });
  await page.getByTestId("filter-route").getByRole("combobox").selectOption({ label: "payments" });
  await expect(table.getByTestId("alert-group-status")).toHaveCount(2);
  await shoot(page, GROUPS, "03-filters", { waitFor: table, replace: snoozedUntil });

  await page.goto(`/alert-groups/${crash.id}`);
  await expect(status).toHaveText("Acknowledged");
  await shoot(page, GROUPS, "04-alert-group", { waitFor: page.getByTestId("alert-group-owner") });
  const timeline = cardOf(page.getByRole("heading", { name: "Timeline", exact: true }));
  await scrollToTop(timeline);
  await shoot(page, GROUPS, "05-timeline", { locator: timeline });

  // Statistics: by route, and the days of one route.
  await nav(page, "Statistics").click();
  await expect(page.getByRole("radio", { name: "By route" })).toBeChecked();
  const payments = page
    .getByTestId("statistics-row")
    .filter({ has: page.getByTestId("statistics-name").getByText("payments", { exact: true }) });
  await expect(payments.getByTestId("statistics-count")).toHaveText("2");
  await shoot(page, GROUPS, "06-statistics", { waitFor: payments });
  await payments.getByRole("button", { name: "payments" }).click();
  const days = page.getByRole("table", { name: "Alert Groups per day of start: payments" });
  await expect(days.getByTestId("day-count")).toHaveText("2");
  await scrollToTop(days);
  await shoot(page, GROUPS, "07-statistics-days", { locator: days, padding: 16 });

  // By team and By people: the people and Teams of C-09's examples, over four Alert Groups of the product "shop".
  const admin = await adminApi();
  let alice: Api | undefined;
  let bob: Api | undefined;
  let terraformToken = "";
  try {
    const aliceId = await ensureLocalUser(admin, "alice", "responder");
    await ensureLocalUser(admin, "bob", "responder");
    await ensureTeam(
      admin,
      "payments",
      [aliceId],
      [{ label: "namespace", op: "=", value: "payments" }],
    );
    await ensureTeam(admin, "search", [], [{ label: "service", op: "=", value: "search" }]);
    await removeNamed(admin, "/api/v1/service-accounts", "terraform");
    const sa = await admin.call<{ id: string }>("POST", "/api/v1/service-accounts", {
      name: "terraform",
      role: "responder",
    });
    const token = await admin.call<{ value: string }>(
      "POST",
      `/api/v1/service-accounts/${sa.id}/tokens`,
      { name: "docs" },
    );
    terraformToken = token.value;
    alice = await Api.signIn("alice", TEAM_SPEC_PASSWORD);
    bob = await Api.signIn("bob", TEAM_SPEC_PASSWORD);
  } finally {
    await admin.dispose();
  }
  const shopAlerts = {
    latency: shop("CheckoutLatencyHigh", { namespace: "payments" }),
    queue: shop("PaymentsQueueDeep", { namespace: "payments" }),
    lag: shop("SearchIndexLag", { service: "search" }),
    gateway: shop("GatewayErrors", { namespace: "payments", service: "search" }),
  } as const;
  const shopSend = async (key: keyof typeof shopAlerts, state: "firing" | "resolved") => {
    await fam("PUT", `/groups/${key}`, {
      receiver: INTEGRATION,
      route: "{}",
      labels: { alertname: shopAlerts[key].labels.alertname },
    });
    await fam("PUT", `/groups/${key}/alerts/a`, { ...shopAlerts[key], status: state });
    await notify(integrationId, key, {
      reason: state === "firing" ? "first notification" : "some alerts resolved",
    });
  };
  const shopGroup = async (key: keyof typeof shopAlerts): Promise<string> => {
    const label = encodeURIComponent(`alertname="${shopAlerts[key].labels.alertname}"`);
    const body = await get<{ items: { alert_group?: { id: string } }[] }>(
      `/api/v1/integrations/${integrationId}/alerts?label=${label}`,
    );
    return body.items[0]?.alert_group?.id ?? "";
  };
  try {
    const ids: Record<string, string> = {};
    await shopSend("latency", "firing");
    ids.latency = await shopGroup("latency");
    await advance(120);
    await run(alice, ids.latency, "acknowledge");
    await shopSend("queue", "firing");
    ids.queue = await shopGroup("queue");
    await advance(240);
    await run(alice, ids.queue, "acknowledge");
    await shopSend("lag", "firing");
    ids.lag = await shopGroup("lag");
    await advance(1800);
    await run(alice, ids.lag, "acknowledge");
    await shopSend("gateway", "firing");
    ids.gateway = await shopGroup("gateway");
    await advance(600);
    await run(bob, ids.gateway, "acknowledge");
    await run(bob, ids.latency, "resolve");
    await run(bob, ids.queue, "resolve");
    const res = await fetch(`${APP}/api/v1/alert-groups/${ids.gateway}/resolve`, {
      method: "POST",
      headers: { Authorization: `Bearer ${terraformToken}`, "Content-Type": "application/json" },
      body: "{}",
    });
    expect(res.ok, `terraform resolves: ${res.status}`).toBe(true);
    await shopSend("lag", "resolved");
  } finally {
    await alice?.dispose();
    await bob?.dispose();
  }
  await move(page, 1);

  const shopFilter = encodeURIComponent(JSON.stringify(['product="shop"']));
  await page.goto(`/statistics?by=team&label=${shopFilter}`);
  const teamRow = (name: string) =>
    page
      .getByTestId("statistics-row")
      .filter({ has: page.getByTestId("statistics-name").getByText(name, { exact: true }) });
  await expect(teamRow("payments").getByTestId("statistics-count")).toHaveText("3");
  await expect(teamRow("search").getByTestId("statistics-count")).toHaveText("2");
  await shoot(page, GROUPS, "08-statistics-by-team", { waitFor: teamRow("payments") });

  await page.goto(`/statistics?by=people&label=${shopFilter}`);
  const people = page.getByTestId("statistics-people-row");
  await expect(
    people.filter({ hasText: "terraform" }).getByTestId("people-service-account"),
  ).toHaveText("Service account");
  await expect(people.getByTestId("people-name")).toHaveText(["alice", "bob", "terraform"]);
  await shoot(page, GROUPS, "09-statistics-by-people", { waitFor: people.first() });
});

/** The time zone of the Working hours of payments, the browser's. */
const BERLIN = "Europe/Berlin";
const WEEK = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"];

/** The business clock of muster dev now: the real clock, which the spec shares with it, plus its offset. */
async function businessNow(): Promise<Date> {
  return new Date(Date.now() + (await devClockOffset()) * 1000);
}

/**
 * Sets the Working hours of the Team payments: every day all day, or every day but today in Berlin, so that a Page made
 * right after falls inside or outside them. Ten minutes before midnight the clock first moves past it, so that today
 * stays today until the Pages are made.
 */
async function paymentsHours(teamId: string, inside: boolean): Promise<void> {
  const clock = new Intl.DateTimeFormat("en-GB", {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
    timeZone: BERLIN,
  });
  if (clock.format(await businessNow()) >= "23:50") {
    await advance(15 * 60);
  }
  const today = new Intl.DateTimeFormat("en-US", { weekday: "long", timeZone: BERLIN })
    .format(await businessNow())
    .toLowerCase();
  const admin = await adminApi();
  try {
    const team = await admin.call<{ name: string; slug: string; etag: string }>(
      "GET",
      `/api/v1/teams/${teamId}`,
    );
    await admin.call(
      "PUT",
      `/api/v1/teams/${teamId}`,
      {
        name: team.name,
        slug: team.slug,
        own_working_hours: true,
        working_hours: {
          days: inside ? WEEK : WEEK.filter((d) => d !== today),
          start: "00:00",
          end: "23:59",
          time_zone: BERLIN,
        },
      },
      { "If-Match": team.etag },
    );
  } finally {
    await admin.dispose();
  }
}

/** An Alert KubePodCrashLooping of the pod in the cluster staging, its own Alert Group on the Route staging. */
async function sendStaging(pod: string, status: "firing" | "resolved"): Promise<void> {
  const name = `staging-${pod}`;
  // Group labels of its own give it a groupKey of its own, so that its Snapshots never leave out the Alert of crash.
  await fam("PUT", `/groups/${name}`, {
    receiver: INTEGRATION,
    route: "{}",
    labels: { alertname: "KubePodCrashLooping", cluster: "staging", pod },
  });
  await fam("PUT", `/groups/${name}/alerts/a`, {
    labels: {
      alertname: "KubePodCrashLooping",
      namespace: "payments",
      pod,
      severity: "warning",
      cluster: "staging",
    },
    annotations: { summary: `Pod payments/${pod} is restarting` },
    status,
  });
  await notify(integrationId, name, {
    reason: status === "firing" ? "first notification" : "some alerts resolved",
  });
}

/** The Alert Group of the pod in the cluster staging. */
async function stagingGroup(pod: string): Promise<string> {
  const label = encodeURIComponent(`pod="${pod}"`);
  let id = "";
  await expect
    .poll(async () => {
      const body = await get<{ items: { alert_group?: { id: string } }[] }>(
        `/api/v1/integrations/${integrationId}/alerts?label=${label}`,
      );
      id = body.items[0]?.alert_group?.id ?? "";
      return id;
    })
    .not.toBe("");
  return id;
}

/** "Who was Paged" of the last 7 days as the API reads it: each login with Paged/Calls/Outside/Not reached. */
async function pagedPeople(): Promise<Record<string, string>> {
  const read = await get<{
    items: {
      user: { login?: string; name: string };
      paged_count: number;
      calls_count: number;
      outside_working_hours_count: number;
      not_reached_count: number;
    }[];
  }>("/api/v1/page-statistics");
  return Object.fromEntries(
    read.items.map((i) => [
      i.user.login ?? i.user.name,
      [i.paged_count, i.calls_count, i.outside_working_hours_count, i.not_reached_count].join("/"),
    ]),
  );
}

test("the dashboard on the Home page", async ({ page }) => {
  test.setTimeout(300_000);
  const admin = await adminApi();
  let paymentsId = "";
  let connectionId = "";
  let gatewayId = "";
  try {
    const aliceId = await ensureLocalUser(admin, "alice", "responder");
    const bobId = await ensureLocalUser(admin, "bob", "responder");
    paymentsId = await teamIdOf(admin, "payments");
    connectionId = await connectionNamed(admin, "Example Mattermost");
    gatewayId = await ensureGateway(admin);
    const destination = await admin.call<{ destination: { id: string } }>(
      "POST",
      "/api/v1/destinations",
      {
        type: "mattermost",
        name: "alerts",
        connection_id: connectionId,
        team_id: "team-dev",
        channel_id: "ch-alerts",
        mentions: NO_MENTIONS,
        limiter: { limit: 50, per_seconds: 1 },
      },
    );
    // A call through the gateway needs a confirmed contact there first.
    await confirmContact("alice", gatewayId, "+12025550143");
    await admin.setUserNotificationRules(aliceId, {
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [{ kind: "mention" }, { kind: "call", gateway_id: gatewayId }],
    });
    const chain = await createChain(admin, "payments", paymentsId, [
      { kind: "page_people", user_ids: [aliceId], importance: "important" },
      { kind: "page_people", user_ids: [bobId], importance: "normal" },
    ]);
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name: "staging",
      matchers: [{ label: "cluster", op: "=", value: "staging" }],
      group_key: ["alertname", "pod"],
      deliver_to_teams: false,
      run_team_chains: false,
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
      chain_entries: [{ chain_id: chain }],
      destination_entries: [
        { destination_id: destination.destination.id, severity_condition: "any" },
      ],
    });
  } finally {
    await admin.dispose();
  }
  await linkMattermost("alice", connectionId, "alice", "u-alice");

  // Inside the Working hours: alice is Paged by a Mention and a call, bob by a Mention that finds no Account link.
  await paymentsHours(paymentsId, true);
  await sendStaging("api-2", "firing");
  const first = await stagingGroup("api-2");
  await expect.poll(pagedPeople, { timeout: 90_000 }).toEqual({ alice: "1/1/0/0", bob: "1/0/0/1" });
  await advance(180);
  const alice = await Api.signIn("alice", TEAM_SPEC_PASSWORD);
  try {
    await run(alice, first, "acknowledge");
  } finally {
    await alice.dispose();
  }
  await advance(720);
  await sendStaging("api-2", "resolved");

  // Outside the Working hours, which now leave out today; Alertmanager resolves it 20 minutes on, never acknowledged.
  await advance(600);
  await paymentsHours(paymentsId, false);
  await sendStaging("api-3", "firing");
  await stagingGroup("api-3");
  await expect
    .poll(pagedPeople, { timeout: 120_000 })
    .toEqual({ alice: "2/2/2/0", bob: "2/0/1/2" });
  await advance(1200);
  await sendStaging("api-3", "resolved");
  await move(page, 1);

  await page.goto("/");
  const dashboard = page.getByTestId("home-dashboard");
  // The 11 Alert Groups of the spec and the 4 that the Alerts still firing after a resolve by hand started.
  await expect(dashboard.getByTestId("figure-alert-groups").getByTestId("figure-value")).toHaveText(
    "15",
  );
  const pagedRows = dashboard.getByTestId("paged-row");
  await expect(pagedRows.getByTestId("paged-name")).toHaveText(["alice", "bob"]);
  await expect(pagedRows.first().getByTestId("paged-outside")).toHaveText("2");
  const noisy = dashboard.getByTestId("noisy-row");
  await expect(noisy.getByTestId("noisy-title")).toHaveText([
    "KubePodCrashLooping",
    "CertificateExpiring",
    "CheckoutLatencyHigh",
    "GatewayErrors",
    "PaymentsQueueDeep",
  ]);
  await expect(noisy.getByTestId("noisy-count")).toHaveText(["3", "2", "2", "2", "2"]);
  await expect(dashboard.getByTestId("paged-outside-note")).toContainText("It counts from");
  // The viewport grows as tall as the page down to the end of the dashboard, which is taller than 800 pixels: the image
  // takes the whole dashboard inside the viewport, with the same width.
  const bottom = await dashboard.evaluate((el) =>
    Math.ceil(el.getBoundingClientRect().bottom + window.scrollY),
  );
  await page.setViewportSize({ width: 1280, height: Math.max(800, bottom + 32) });
  await shoot(page, GROUPS, "10-dashboard", { locator: dashboard, padding: 16 });
});

test("the Attach dialog and the main Alert Group", async ({ page }) => {
  const { PostgresPrimaryDown: main, CheckoutLatencyHigh: attached } = await seedAttach("docs", [
    { name: "PostgresPrimaryDown", route: "db", severity: "warning" },
    { name: "CheckoutLatencyHigh", route: "pay", severity: "critical" },
  ]);
  if (main === undefined || attached === undefined) {
    throw new Error("Both Alert Groups are required for the Attach and Detach screenshots");
  }
  await move(page, 2);

  await page.goto(`/alert-groups/${attached.id}`);
  await page.getByRole("button", { name: "Attach to #…" }).click();
  const dialog = page.getByRole("dialog", {
    name: `Attach #${attached.number} to the main Alert Group`,
  });
  await dialog.getByLabel("Number or title").fill(String(main.number));
  await expect(dialog.getByRole("radio")).toHaveCount(1);
  await dialog.getByRole("radio", { name: new RegExp(`#${main.number} ${main.title}`) }).check();
  await expect(dialog.getByTestId("attach-preview-chains")).toContainText("docs-payments");
  await expect(dialog.getByTestId("attach-critical-warning")).toBeVisible();
  await shoot(page, GROUPS, "11-attach-dialog", { locator: dialog });

  await dialog.getByRole("button", { name: "Attach", exact: true }).click();
  await expect(page.getByTestId("notice-attached")).toBeVisible();
  await page.goto(`/alert-groups/${main.id}`);
  const section = page.getByTestId("attached-alert-groups");
  await expect(section.getByRole("heading", { name: "Attached Alert Groups" })).toBeVisible();
  await expect(section.getByTestId("attached-alert-group")).toContainText(attached.title);
  await expect(page.getByTestId("alert-group-header").getByTestId("attached-count")).toHaveText(
    "1 attached",
  );
  const bottom = await section.evaluate((el) =>
    Math.ceil(el.getBoundingClientRect().bottom + window.scrollY),
  );
  await page.setViewportSize({ width: 1280, height: Math.max(800, bottom + 32) });
  await shoot(page, GROUPS, "12-main-alert-group", { waitFor: section });
});

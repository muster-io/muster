// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The screenshots of "Testing a Destination" (docs/concepts/testing-a-destination.md), all in
// docs/assets/screenshots/concepts/testing-a-destination/. Through the API the spec sets up scenarios 1 and 5 of C-42
// as the end-to-end suite of the Escalation chains does: the Mattermost Destinations "infra-critical", whose Mention
// entries name the group devops and olga, who has no Account link, and "infra-notice"; the Route "Infrastructure"
// naming both and the chains "devops" (Page the On-call of Main normally, wait 10 minutes, Page them importantly, wait
// 15 minutes) and "quiet"; the Team "payments" with Working hours Monday to Friday, naming infra-critical and the chain
// "payments" (Page the On-call of Weekdays only during Working hours, wait 10 minutes, Page petr importantly); ivan,
// On-call of Main, linked to the fake Mattermost's ivan and with a confirmed contact at the demo gateway, whose
// important rule is a call. The Admin opens the Test tab of infra-critical, starts the step-by-step test from the
// example at the Severity level critical and reads its first step with the request and "Would mention:"; then plays
// all chains for critical from the next Saturday at 03:00 and reads the timeline. Nothing is sent by the play, and the
// development clock does not move, so this is no clock spec. The spec removes what it created. The names carry the
// key of the spec, which the images show without it; the demo gateway is shown as "Phone gateway".

import { expect, type Page } from "@playwright/test";

import {
  adminApi,
  type Api,
  checkConnection,
  confirmContact,
  connectionNamed,
  createChain,
  devClockOffset,
  ensureGateway,
  ensureLocalUser,
  fmm,
  linkMattermost,
  removeChains,
  removeNamed,
  removeRoute,
  removeSchedulesOf,
  removeTeamsBySlug,
  setTeamChains,
  signInAdmin,
} from "../support";
import { capture, test } from "./capture";

const DOCS = "concepts/testing-a-destination";
const KEY = "tdocs";
const ZONE = "Europe/Berlin";
const PHONE = "+10000002390";
const ALLOWED = "localhost 127.0.0.1";
const CRIT = `infra-critical-${KEY}`;
const NOTICE = `infra-notice-${KEY}`;
const ROUTE = `Infrastructure-${KEY}`;
const DEVOPS = `devops-${KEY}`;
const PAYMENTS = `payments-${KEY}`;
const IVAN = `${KEY}-ivan`;
const PETR = `${KEY}-petr`;
const OLGA = `${KEY}-olga`;
const USERS = [IVAN, PETR, OLGA];
const WORKING_HOURS = {
  days: ["monday", "tuesday", "wednesday", "thursday", "friday"],
  start: "09:00",
  end: "18:00",
  time_zone: ZONE,
};
/** What the images show instead of the names that carry the key of the spec, the longest first. */
const SHOWN: [string, string][] = [
  [CRIT, "infra-critical"],
  [NOTICE, "infra-notice"],
  [ROUTE, "Infrastructure"],
  [`${KEY}-payments`, "payments"],
  [`${KEY}-devops`, "devops"],
  [`${KEY}-quiet`, "quiet"],
  [PAYMENTS, "payments"],
  [DEVOPS, "devops"],
  [IVAN, "ivan"],
  [PETR, "petr"],
  [OLGA, "olga"],
  ["Example Gateway", "Phone gateway"],
];

test.describe.configure({ mode: "serial" });

const ids = { crit: "", notice: "" };

async function cleanUp(admin: Api): Promise<void> {
  await removeRoute(admin, ROUTE);
  await removeChains(admin, `${KEY}-`);
  await removeSchedulesOf(admin, [DEVOPS, PAYMENTS]);
  await removeTeamsBySlug(admin, [DEVOPS, PAYMENTS]);
  for (const name of [CRIT, NOTICE]) {
    await removeNamed(admin, "/api/v1/destinations", name, "?limit=500");
  }
  // Deleting a User deletes their Account links and contacts.
  for (const login of USERS) {
    const found = await admin.call<{ items: { id: string; login?: string }[] }>(
      "GET",
      `/api/v1/user-directory?q=${encodeURIComponent(login)}`,
    );
    for (const u of found.items.filter((x) => x.login === login)) {
      await admin.call("DELETE", `/api/v1/users/${u.id}`);
    }
  }
}

async function mattermostDestination(
  admin: Api,
  name: string,
  channel: string,
  mentions: unknown[],
): Promise<string> {
  const created = await admin.call<{ destination: { id: string } }>(
    "POST",
    "/api/v1/destinations",
    {
      type: "mattermost",
      name,
      connection_id: await connectionNamed(admin, "Example Mattermost"),
      team_id: "team-dev",
      channel_id: channel,
      limiter: { limit: 200, per_seconds: 1 },
      mention_entries: mentions,
    },
  );
  return created.destination.id;
}

/** A Schedule of the Team with one person On-call all day from a month ago, on the days given, in Berlin. */
async function schedule(
  admin: Api,
  teamId: string,
  name: string,
  userId: string,
  days: string[] | null,
): Promise<string> {
  const created = await admin.call<{ id: string }>("POST", "/api/v1/schedules", {
    team_id: teamId,
    name,
    time_zone: ZONE,
    rotation_layers: [
      {
        name: "Days",
        user_ids: [userId],
        shift_length: "day",
        handover_time: "00:00",
        start_date: new Date(Date.now() - 30 * 86_400_000).toISOString().slice(0, 10),
        limits: days === null ? null : { days },
      },
    ],
  });
  return created.id;
}

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await fmm("PUT", "/config", { allowed_untrusted_internal_connections: ALLOWED });
  await fmm("DELETE", "/faults");
  const admin = await adminApi();
  try {
    await cleanUp(admin);
    const mattermost = await connectionNamed(admin, "Example Mattermost");
    // The check learns the bot, whose press of the first button proves that presses reach Muster.
    await checkConnection(admin, mattermost);
    const gateway = await ensureGateway(admin);
    const ivan = await ensureLocalUser(admin, IVAN, "responder");
    const petr = await ensureLocalUser(admin, PETR, "responder");
    const olga = await ensureLocalUser(admin, OLGA, "responder");
    await confirmContact(IVAN, gateway, PHONE);
    await linkMattermost(IVAN, mattermost, "ivan", "u-ivan");
    await admin.setUserNotificationRules(ivan, {
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [{ kind: "call", gateway_id: gateway }],
    });
    await admin.setUserNotificationRules(petr, {
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
    });
    ids.crit = await mattermostDestination(admin, CRIT, "ch-infra-critical", [
      { target: { kind: "group", group: "devops" }, events: ["new_alert_group"] },
      { target: { kind: "user", user_id: olga }, events: ["new_alert_group"] },
    ]);
    ids.notice = await mattermostDestination(admin, NOTICE, "ch-infra-notice", []);
    const devops = await admin.call<{ id: string }>("POST", "/api/v1/teams", {
      name: DEVOPS,
      slug: DEVOPS,
      own_working_hours: false,
      destination_entries: [],
    });
    const payments = await admin.call<{ id: string }>("POST", "/api/v1/teams", {
      name: PAYMENTS,
      slug: PAYMENTS,
      own_working_hours: true,
      working_hours: WORKING_HOURS,
      destination_entries: [{ destination_id: ids.crit, severity_condition: "any" }],
    });
    await admin.call("POST", `/api/v1/teams/${devops.id}/users`, { user_id: ivan });
    await admin.call("POST", `/api/v1/teams/${payments.id}/users`, { user_id: petr });
    const main = await schedule(admin, devops.id, "Main", ivan, null);
    const weekdays = await schedule(admin, payments.id, "Weekdays", petr, WORKING_HOURS.days);
    const devopsChain = await createChain(admin, `${KEY}-devops`, devops.id, [
      { kind: "page_on_call", schedule_id: main, importance: "normal" },
      { kind: "wait", wait_seconds: 600 },
      { kind: "page_on_call", schedule_id: main, importance: "important" },
      { kind: "wait", wait_seconds: 900 },
    ]);
    const paymentsChain = await createChain(admin, `${KEY}-payments`, payments.id, [
      { kind: "page_on_call", schedule_id: weekdays, working_hours_only: true },
      { kind: "wait", wait_seconds: 600 },
      { kind: "page_people", user_ids: [petr], importance: "important" },
    ]);
    const quiet = await createChain(admin, `${KEY}-quiet`, devops.id, [
      { kind: "page_people", user_ids: [ivan], importance: "normal" },
    ]);
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name: ROUTE,
      group_key: ["alertname", "system"],
      deliver_to_teams: true,
      run_team_chains: true,
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
      matchers: [{ label: "category", op: "=", value: KEY }],
      destination_entries: [
        { destination_id: ids.crit, severity_condition: "any" },
        { destination_id: ids.notice, severity_condition: "any" },
      ],
      chain_entries: [
        { chain_id: devopsChain },
        { chain_id: quiet, severity_condition: "below_critical" },
      ],
    });
    await setTeamChains(admin, PAYMENTS, [{ chain_id: paymentsChain }]);
  } finally {
    await admin.dispose();
  }
});

test.afterAll(async () => {
  await fmm("PUT", "/config", { allowed_untrusted_internal_connections: ALLOWED });
  await fmm("DELETE", "/faults");
  const admin = await adminApi();
  try {
    await cleanUp(admin);
  } finally {
    await admin.dispose();
  }
});

/** The next Saturday in Berlin after the business clock's now, as a `datetime-local` value at 03:00. */
async function nextSaturday(): Promise<string> {
  const now = new Date(Date.now() + (await devClockOffset()) * 1000);
  const day = new Intl.DateTimeFormat("en-CA", {
    timeZone: ZONE,
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).format(now);
  const [y = 1970, m = 1, d = 1] = day.split("-").map(Number);
  const weekday = new Date(Date.UTC(y, m - 1, d)).getUTCDay();
  const ahead = (6 - weekday + 7) % 7 || 7;
  return `${new Date(Date.UTC(y, m - 1, d + ahead)).toISOString().slice(0, 10)}T03:00`;
}

async function openTest(page: Page): Promise<void> {
  await page.goto(`/destinations/${ids.crit}`);
  const panel = page.getByTestId("destination-test-preview");
  await panel.getByRole("tab", { name: "Test" }).click();
  await panel.getByLabel("Based on").selectOption({ label: "Example" });
}

test("a step of the step-by-step test with its request and Would mention:", async ({ page }) => {
  await signInAdmin(page);
  await openTest(page);
  const section = page.getByTestId("destination-step-test");
  await section.getByLabel("Severity level").selectOption("critical");
  await section.getByRole("button", { name: "Start", exact: true }).click();
  const first = section.getByTestId("test-run-step").first();
  await expect(first.getByTestId("test-run-step-title")).toHaveText("Created: Sent");
  // The Team payments names this Destination, so the entry of its Team mention is listed with its reason too.
  await expect(first.getByTestId("test-run-would-mention")).toHaveText(
    `Would mention: @devops, ${OLGA} (has no linked Mattermost account), ${PAYMENTS} (Team ${PAYMENTS}, the Team has no Team mention for this Connection)`,
  );
  await first.getByText("Request", { exact: true }).first().click();
  await capture(page, DOCS, "01-step", {
    locator: section,
    waitFor: first.getByTestId("test-run-would-mention"),
    // The requests name the fake Mattermost server of muster dev, which no image shows.
    replace: [
      ["http://127.0.0.1:18065", "https://chat.example.org"],
      ["http://localhost:8080", "https://muster.example.org"],
      ["muster-dev-bot", "muster-bot"],
      ...SHOWN,
    ],
  });
  await section.getByRole("button", { name: "End the test" }).click();
});

test("the timeline of the Escalation chains from a Saturday at 03:00", async ({ page }) => {
  await signInAdmin(page);
  await openTest(page);
  const section = page.getByTestId("destination-chain-play");
  await section.getByLabel("Severity level").selectOption("critical");
  await expect(section.getByTestId("chain-play-offer")).toHaveCount(2);
  await section.getByRole("radio", { name: "A date and time" }).check();
  await section.getByLabel("Date and time of the start").fill(await nextSaturday());
  const before = await devClockOffset();
  await section.getByRole("button", { name: "Play", exact: true }).click();
  await expect(section.getByTestId("chain-play-timeline")).toBeVisible();
  await expect(section.getByTestId("chain-play-unclaimed")).toBeVisible();
  expect(await devClockOffset()).toBe(before);
  await capture(page, DOCS, "02-chains-timeline", {
    locator: section,
    waitFor: section.getByTestId("chain-play-unclaimed"),
    replace: SHOWN,
  });
});

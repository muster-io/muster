// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Escalation chains of the Destination test against `muster dev`: Verification steps 1 to 6 of its story, in
// English and Russian, with C-42 scenario 5 made through the API, since `muster dev` seeds none of it. The Route
// "Infrastructure" naming infra-critical and infra-notice and the chains "devops" (Page the On-call of Main normally,
// wait 10 minutes, Page them importantly, wait 15 minutes) and "quiet" (below critical only); the Team payments with
// Working hours Monday to Friday in Berlin, naming infra-critical and the chain "payments" (Page the On-call of
// Weekdays only during Working hours, wait 10 minutes, Page s238-petr importantly); s238-ivan On-call of Main, linked
// to the fake Mattermost's ivan, with a confirmed contact at the demo gateway "Example Gateway" and the important rule
// "call at once"; s238-petr without an Account link. "Test" → "Escalation chains" offers devops and payments for
// critical, and quiet beside them for warning; "All chains" from a Saturday 03:00 plays the timeline of scenario 5,
// while the fake Mattermost server and the fake gateway receive nothing and the development clock stays; a Saturday
// without ivan in Main shows the gap; "Now" starts at the business clock's now; playing while a step-by-step run is
// going on adds no Thread reply to its Test message. A chain offered from two Routes chosen twice is refused at the
// form, as is a 403, and the last timeline stays; another Severity level clears the problem, and a refused read of the
// offers is shown and announced. A Destination no chain Pages in says so, with the link for the Admin;
// a Responder has no Escalation chains. No Content Security Policy violation.

import { expect, type Locator, type Page, test } from "@playwright/test";

import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  checkConnection,
  confirmContact,
  connectionNamed,
  devClockOffset,
  ensureGateway,
  ensureLocalUser,
  fbr,
  fmm,
  linkMattermost,
  removeNamed,
  removeRoute,
  removeSchedulesOf,
  removeTeamsBySlug,
  setTeamChains,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
  withDirectPages,
} from "./support";

test.describe.configure({ mode: "serial" });

const CRIT = "infra-critical";
const NOTICE = "infra-notice";
const NONE = "s238-no-chains";
const ROUTE = "Infrastructure";
const SEARCH = "s238-search";
const TEAMS = ["devops", "payments"];
const CHAINS = ["devops", "payments", "quiet"];
const IVAN = "s238-ivan";
const PETR = "s238-petr";
const RESPONDER = "s238-responder";
const USERS = [IVAN, PETR, RESPONDER];
const ZONE = "Europe/Berlin";
const PHONE = "+10000002380";
const WORKING_HOURS = {
  days: ["monday", "tuesday", "wednesday", "thursday", "friday"],
  start: "09:00",
  end: "18:00",
  time_zone: ZONE,
};

const ids = {
  crit: "",
  notice: "",
  none: "",
  devops: "",
  devopsTeam: "",
  main: "",
  ivan: "",
  gateway: "",
};

interface FakePost {
  id: string;
  root_id: string;
  channel_id: string;
}

interface PlayAnswer {
  start: string;
  moments: unknown[];
  unclaimed_at: string | null;
}

/** Deletes the chains with these names: the Teams that name one stop naming it, the Routes are deleted before. */
async function removeChainsNamed(admin: Api, names: string[]): Promise<void> {
  const list = await admin.call<{
    items: {
      id: string;
      name: string;
      etag: string;
      referrers: { teams: { team: { slug: string } }[] };
    }[];
  }>("GET", "/api/v1/escalation-chains?limit=500");
  for (const chain of list.items.filter((c) => names.includes(c.name))) {
    for (const { team } of chain.referrers.teams) {
      await setTeamChains(admin, team.slug, []);
    }
    const fresh = await admin.call<{ etag: string }>(
      "GET",
      `/api/v1/escalation-chains/${chain.id}`,
    );
    await admin.call("DELETE", `/api/v1/escalation-chains/${chain.id}`, undefined, {
      "If-Match": fresh.etag,
    });
  }
}

/** Removes what the spec made, in the order the references allow; it is safe to call twice. */
async function cleanUp(admin: Api): Promise<void> {
  await removeRoute(admin, SEARCH);
  await removeRoute(admin, ROUTE);
  await removeChainsNamed(admin, CHAINS);
  await removeSchedulesOf(admin, TEAMS);
  await removeTeamsBySlug(admin, TEAMS);
  for (const name of [CRIT, NOTICE, NONE]) {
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

async function mattermostDestination(admin: Api, name: string, channel: string): Promise<string> {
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
    },
  );
  return created.destination.id;
}

async function paging(admin: Api): Promise<unknown> {
  const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  return profiles.items.find((p) => p.id === "paging")?.policy;
}

/** A Schedule of the Team with one person On-call all day from a week ago, on the days given, in Berlin. */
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
    rotation_layers: [rotationLayer(userId, days)],
  });
  return created.id;
}

function rotationLayer(userId: string, days: string[] | null): Record<string, unknown> {
  return {
    name: "Days",
    user_ids: [userId],
    shift_length: "day",
    handover_time: "00:00",
    start_date: new Date(Date.now() - 30 * 86_400_000).toISOString().slice(0, 10),
    limits: days === null ? null : { days },
  };
}

test.beforeAll(async () => {
  test.setTimeout(120_000);
  const admin = await adminApi();
  try {
    await cleanUp(admin);
    const mattermost = await connectionNamed(admin, "Example Mattermost");
    await checkConnection(admin, mattermost);
    ids.gateway = await ensureGateway(admin);
    const ivan = await ensureLocalUser(admin, IVAN, "responder");
    const petr = await ensureLocalUser(admin, PETR, "responder");
    await ensureLocalUser(admin, RESPONDER, "responder");
    await confirmContact(IVAN, ids.gateway, PHONE);
    await linkMattermost(IVAN, mattermost, "ivan", "u-ivan");
    await admin.setUserNotificationRules(ivan, {
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [{ kind: "call", gateway_id: ids.gateway }],
    });
    // petr's own rules, so that the Organization's, which other specs change, do not move the timeline.
    await admin.setUserNotificationRules(petr, {
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
    });
    ids.crit = await mattermostDestination(admin, CRIT, "ch-infra-critical");
    ids.notice = await mattermostDestination(admin, NOTICE, "ch-infra-notice");
    ids.none = await mattermostDestination(admin, NONE, "ch-search-notice");
    const devops = await admin.call<{ id: string }>("POST", "/api/v1/teams", {
      name: "devops",
      slug: "devops",
      own_working_hours: false,
      destination_entries: [],
    });
    const payments = await admin.call<{ id: string }>("POST", "/api/v1/teams", {
      name: "payments",
      slug: "payments",
      own_working_hours: true,
      working_hours: WORKING_HOURS,
      destination_entries: [{ destination_id: ids.crit, severity_condition: "any" }],
    });
    await admin.call("POST", `/api/v1/teams/${devops.id}/users`, { user_id: ivan });
    await admin.call("POST", `/api/v1/teams/${payments.id}/users`, { user_id: petr });
    ids.ivan = ivan;
    ids.devopsTeam = devops.id;
    ids.main = await schedule(admin, devops.id, "Main", ivan, null);
    const weekdays = await schedule(admin, payments.id, "Weekdays", petr, WORKING_HOURS.days);
    const chain = async (name: string, team: string, steps: unknown[]) =>
      (
        await admin.call<{ id: string }>("POST", "/api/v1/escalation-chains", {
          name,
          owning_team_id: team,
          steps,
        })
      ).id;
    ids.devops = await chain("devops", devops.id, [
      { kind: "page_on_call", schedule_id: ids.main, importance: "normal" },
      { kind: "wait", wait_seconds: 600 },
      { kind: "page_on_call", schedule_id: ids.main, importance: "important" },
      { kind: "wait", wait_seconds: 900 },
    ]);
    const paymentsChain = await chain("payments", payments.id, [
      { kind: "page_on_call", schedule_id: weekdays, working_hours_only: true },
      { kind: "wait", wait_seconds: 600 },
      { kind: "page_people", user_ids: [petr], importance: "important" },
    ]);
    const quiet = await chain("quiet", devops.id, [
      { kind: "page_people", user_ids: [ivan], importance: "normal" },
    ]);
    await admin.call("POST", "/api/v1/routes", {
      name: ROUTE,
      group_key: ["alertname", "system"],
      deliver_to_teams: true,
      run_team_chains: true,
      policy: await paging(admin),
      matchers: [{ label: "category", op: "=", value: "s238" }],
      destination_entries: [
        { destination_id: ids.crit, severity_condition: "any" },
        { destination_id: ids.notice, severity_condition: "any" },
      ],
      chain_entries: [
        { chain_id: ids.devops },
        { chain_id: quiet, severity_condition: "below_critical" },
      ],
    });
    const team = await admin.context.get(`/api/v1/teams/${payments.id}`);
    const { etag } = team.headers();
    await admin.call(
      "PUT",
      `/api/v1/teams/${payments.id}`,
      {
        name: "payments",
        slug: "payments",
        own_working_hours: true,
        working_hours: WORKING_HOURS,
        destination_entries: [{ destination_id: ids.crit, severity_condition: "any" }],
        chain_entries: [{ chain_id: paymentsChain }],
      },
      { "If-Match": etag ?? "" },
    );
  } finally {
    await admin.dispose();
  }
});

test.afterAll(async () => {
  const admin = await adminApi();
  try {
    await adminLanguage(admin, "en");
    await cleanUp(admin);
  } finally {
    await admin.dispose();
  }
});

async function adminLanguage(admin: Api, language: "en" | "ru"): Promise<void> {
  const me = await admin.call<{ user: { name: string } }>("GET", "/api/v1/me");
  await admin.call("PUT", "/api/v1/me", { name: me.user.name, language });
}

/** "Test" → "Escalation chains" of the Destination, from the example. */
async function openChains(page: Page, id: string, tab = "Test"): Promise<Locator> {
  await page.goto(`/destinations/${id}`);
  const panel = page.getByTestId("destination-test-preview");
  await panel.getByRole("tab", { name: tab }).click();
  const section = page.getByTestId("destination-chain-play");
  await expect(section.getByRole("heading", { level: 3 })).toBeVisible();
  return section;
}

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

/** An instant on the wall clock of Berlin, as a `datetime-local` value. */
function berlinWall(iso: string): string {
  const p = Object.fromEntries(
    new Intl.DateTimeFormat("en-GB", {
      timeZone: ZONE,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
    })
      .formatToParts(new Date(iso))
      .map((x) => [x.type, x.value]),
  );
  return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}`;
}

/** The start as the page writes it, in Berlin: "Sat, Dec 12, 03:00". */
function startText(iso: string, language = "en-US"): string {
  return new Intl.DateTimeFormat(language, {
    weekday: "short",
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
    timeZone: ZONE,
  }).format(new Date(iso));
}

/** Presses "Play" and returns the request's body and the answer the page shows. */
async function play(
  page: Page,
  section: Locator,
  name = "Play",
): Promise<{ body: Record<string, unknown>; answer: PlayAnswer }> {
  const answered = page.waitForResponse(
    (r) => r.url().endsWith("/chain-plays") && r.request().method() === "POST",
  );
  await section.getByRole("button", { name, exact: true }).click();
  const res = await answered;
  expect(res.status()).toBe(200);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the request the page sent, which the spec checks
  const body = res.request().postDataJSON() as Record<string, unknown>;
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the timeline the server answered
  const answer = (await res.json()) as PlayAnswer;
  await expect(section.getByTestId("chain-play-timeline")).toBeVisible();
  return { body, answer };
}

/** The moment of the timeline whose "+N min" is offset. */
function moment(section: Locator, offset: string): Locator {
  return section
    .locator('[data-testid="chain-play-moment"], [data-testid="chain-play-unclaimed"]')
    .filter({
      has: section.page().getByTestId("chain-play-offset").getByText(offset, { exact: true }),
    });
}

async function chooseSaturday(section: Locator): Promise<string> {
  const value = await nextSaturday();
  await section.getByRole("radio", { name: "A date and time" }).check();
  await section.getByLabel("Date and time of the start").fill(value);
  return value;
}

/** The posts of the fake Mattermost server in the channel of infra-critical. */
async function posts(): Promise<FakePost[]> {
  return (await fmm<FakePost[]>("GET", "/posts")).filter(
    (p) => p.channel_id === "ch-infra-critical",
  );
}

/** The fake servers' counts and the development clock, which playing leaves as they were. */
async function effects(): Promise<{ posts: number; calls: number; clock: number }> {
  return {
    posts: (await fmm<unknown[]>("GET", "/posts")).length,
    calls: (await fbr<unknown[]>("GET", "/notifications")).length,
    clock: await devClockOffset(),
  };
}

test("offers devops of the Route and payments of the Team for critical, with quiet for warning", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  const section = await openChains(page, ids.crit);
  await expect(section.getByRole("heading", { name: "Escalation chains" })).toBeVisible();
  await expect(section.getByTestId("chain-play-hint")).toHaveText(
    "“Play” computes how the Escalation chains would run on such an Alert Group if nobody acknowledged it, and shows the timeline at once. Nothing is sent to anyone and nothing is recorded: the moments are computed, and the clock does not move. It reads the chains, Schedules, Notification rules, Account links and contacts as they are now, and the timeline is shown only on this page.",
  );
  // 1. "Example" and "critical": devops and payments, each with its Destinations.
  await section.getByLabel("Severity level").selectOption("critical");
  const names = section.getByTestId("chain-play-offer-name");
  await expect(names).toHaveText(["devops · Route Infrastructure", "payments · Team payments"]);
  await expect(section.getByTestId("chain-play-offer-destinations")).toHaveText([
    "Pages in the Threads of infra-critical and infra-notice",
    "Pages in the Threads of infra-critical",
  ]);
  await expect(section.getByLabel("All chains")).toBeChecked();
  await shot(page, "s238-offers");
  // 5. "Warning": the chains whose condition a warning meets, quiet among them.
  await section.getByLabel("Severity level").selectOption("warning");
  await expect(names).toHaveText([
    "devops · Route Infrastructure",
    "payments · Team payments",
    "quiet · Route Infrastructure",
  ]);
  expect(csp).toEqual([]);
});

test("All chains from a Saturday 03:00 plays scenario 5, sending nothing and leaving the clock", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  const section = await openChains(page, ids.crit);
  await section.getByLabel("Severity level").selectOption("critical");
  await expect(section.getByTestId("chain-play-offer")).toHaveCount(2);
  // 2. "All chains", "Start from" a Saturday at 03:00, "Play".
  const value = await chooseSaturday(section);
  const before = await effects();
  const { body, answer } = await play(page, section);
  // 4. Nothing was sent to the fake Mattermost server or the fake gateway, and the development clock stayed.
  expect(await effects()).toEqual(before);
  // "All chains": the plays left out; the start the chosen wall time of Berlin, the person's time zone (the browser's
  // here, as the profile names none).
  const { start, ...rest } = body;
  expect(rest).toEqual({ source: { kind: "example" }, severity_level: "critical" });
  expect(Date.parse(String(start))).toBe(Date.parse(answer.start));
  expect(berlinWall(answer.start)).toBe(value);
  await expect(section.getByTestId("chain-play-played")).toHaveText(
    `Played: Example · Severity level: critical · Start: ${startText(answer.start)} · 3 moments`,
  );
  // As C-42 scenario 5 writes them: one line for each Page — the first Mention of the rule of a person it names is
  // the Page's own, and a person it would not reach ends its line —; petr's later Mention has lines of its own.
  await expect(moment(section, "+0 min").getByTestId("chain-play-entry")).toHaveText([
    "devops · Step 1 · would Page @s238-ivan (On-call of devops, Main) normally in the Threads of infra-critical and infra-notice",
    "payments · Step 1 · skipped: only during Working hours",
  ]);
  await expect(moment(section, "+10 min").getByTestId("chain-play-entry")).toHaveText([
    "devops · Step 3 · would call @s238-ivan through Example Gateway by their important Notification rule",
    "payments · Step 3 · would Page @s238-petr importantly in the Threads of infra-critical: Page not delivered, @s238-petr has no linked Mattermost account",
  ]);
  await expect(moment(section, "+10 min").getByTestId("chain-play-not-delivered")).toHaveText(
    "Page not delivered, @s238-petr has no linked Mattermost account",
  );
  await expect(moment(section, "+15 min").getByTestId("chain-play-entry")).toHaveText([
    "payments · Step 3 · would mention @s238-petr by their important Notification rule in the Threads of infra-critical",
    "payments · Step 3 · Page not delivered: @s238-petr has no linked Mattermost account",
  ]);
  await expect(moment(section, "+25 min").getByTestId("chain-play-unclaimed-text")).toHaveText(
    "the chains have run out: Unclaimed",
  );
  await expect(moment(section, "+0 min").locator("time")).toHaveText("Sat 03:00");
  // The same timeline as the operation answers it directly, as curl would.
  const admin = await adminApi();
  try {
    const direct = await admin.call<PlayAnswer>(
      "POST",
      `/api/v1/destinations/${ids.crit}/chain-plays`,
      body,
    );
    expect(direct).toEqual(answer);
  } finally {
    await admin.dispose();
  }
  await shot(page, "s238-timeline");
  expect(csp).toEqual([]);
});

test("a Saturday without ivan in Main shows the gap, and Now starts at the business clock's now", async ({
  page,
}) => {
  await signInAdmin(page);
  const section = await openChains(page, ids.crit);
  await section.getByLabel("Severity level").selectOption("critical");
  await expect(section.getByTestId("chain-play-offer")).toHaveCount(2);
  // 3. ivan leaves Main on the weekends: the Saturday has a gap.
  const admin = await adminApi();
  const setMain = async (days: string[] | null) => {
    const res = await admin.context.get(`/api/v1/schedules/${ids.main}`);
    await admin.call(
      "PUT",
      `/api/v1/schedules/${ids.main}`,
      {
        team_id: ids.devopsTeam,
        name: "Main",
        time_zone: ZONE,
        rotation_layers: [rotationLayer(ids.ivan, days)],
      },
      { "If-Match": res.headers().etag ?? "" },
    );
  };
  try {
    await setMain(WORKING_HOURS.days);
    await chooseSaturday(section);
    await play(page, section);
    await expect(moment(section, "+0 min").getByTestId("chain-play-entry")).toHaveText([
      "devops · Step 1 · skipped: a gap in the Schedule",
      "payments · Step 1 · skipped: only during Working hours",
    ]);
    await expect(moment(section, "+10 min").getByTestId("chain-play-entry").first()).toHaveText(
      "devops · Step 3 · skipped: a gap in the Schedule",
    );
    await shot(page, "s238-gap");
  } finally {
    await setMain(null);
    await admin.dispose();
  }
  // "Now": the start is the business clock's now, and the timeline moves with it.
  await section.getByRole("radio", { name: "Now" }).check();
  const now = Date.now() + (await devClockOffset()) * 1000;
  const { body, answer } = await play(page, section);
  expect(body).toEqual({ source: { kind: "example" }, severity_level: "critical" });
  expect(Math.abs(Date.parse(answer.start) - now)).toBeLessThan(60_000);
  await expect(section.getByTestId("chain-play-played")).toHaveText(
    `Played: Example · Severity level: critical · Start: ${startText(answer.start)} · 3 moments`,
  );
  await expect(moment(section, "+0 min").getByTestId("chain-play-entry").first()).toHaveText(
    "devops · Step 1 · would Page @s238-ivan (On-call of devops, Main) normally in the Threads of infra-critical and infra-notice",
  );
  await shot(page, "s238-now");
});

test("playing while a step-by-step run is going on adds no Thread reply to its Test message", async ({
  page,
}) => {
  await signInAdmin(page);
  const section = await openChains(page, ids.crit);
  // 5. A step-by-step run in the same panel.
  const run = page.getByTestId("destination-step-test");
  await run.getByLabel("Severity level").selectOption("critical");
  await run.getByRole("button", { name: "Start", exact: true }).click();
  await expect(run.getByTestId("test-run-step-title").first()).toHaveText("Created: Sent");
  const root = (await posts()).filter((p) => p.root_id === "").at(-1);
  expect(root).toBeDefined();
  const replies = async () => (await posts()).filter((p) => p.root_id === root?.id).length;
  const before = { all: (await posts()).length, replies: await replies() };
  await section.getByLabel("Severity level").selectOption("critical");
  await expect(section.getByTestId("chain-play-offer")).toHaveCount(2);
  await play(page, section);
  await expect(section.getByTestId("chain-play-moment")).toHaveCount(3);
  expect({ all: (await posts()).length, replies: await replies() }).toEqual(before);
  await run.getByRole("button", { name: "End the test" }).click();
  await expect(run.getByTestId("test-run-ended")).toBeVisible();
});

test("a refusal shows its problem at the form and keeps the last timeline", async ({ page }) => {
  // A second Route naming infra-critical and devops: devops is offered from each.
  const admin = await adminApi();
  try {
    await admin.call("POST", "/api/v1/routes", {
      name: SEARCH,
      group_key: ["alertname"],
      policy: await paging(admin),
      matchers: [{ label: "category", op: "=", value: "s238-search" }],
      destination_entries: [{ destination_id: ids.crit, severity_condition: "any" }],
      chain_entries: [{ chain_id: ids.devops }],
    });
  } finally {
    await admin.dispose();
  }
  try {
    await signInAdmin(page);
    const section = await openChains(page, ids.crit);
    await section.getByLabel("Severity level").selectOption("critical");
    const names = section.getByTestId("chain-play-offer-name");
    await expect(names).toHaveText([
      "devops · Route Infrastructure",
      "devops · Route s238-search",
      "payments · Team payments",
    ]);
    // "All chains" plays devops once, from the source's Route.
    await play(page, section);
    await expect(section.getByTestId("chain-play-moment")).toHaveCount(3);
    // devops chosen from both Routes is refused: an Alert Group has one Route.
    await section.getByRole("checkbox", { name: /^payments · Team payments/ }).uncheck();
    await expect(section.getByLabel("All chains")).not.toBeChecked();
    await section.getByRole("button", { name: "Play", exact: true }).click();
    await expect(section.getByTestId("chain-play-error")).toHaveText(
      "A chain is chosen twice, from two Routes: an Alert Group runs it once, from one Route. Choose one of them.",
    );
    await expect(section.getByTestId("chain-play-moment")).toHaveCount(3);
    await shot(page, "s238-refused");
    // A 403 of the operation, as a person who lost destinations:test meets it.
    await page.route(/\/chain-plays$/, (route) =>
      route.fulfill({
        status: 403,
        contentType: "application/problem+json",
        body: JSON.stringify({ type: "about:blank", title: "Forbidden", status: 403 }),
      }),
    );
    await section.getByRole("button", { name: "Play", exact: true }).click();
    await expect(section.getByTestId("chain-play-error")).toHaveText(
      "You do not have permission to do this.",
    );
    await expect(section.getByTestId("chain-play-moment")).toHaveCount(3);
    // The problem belongs to the Severity level it was met with: another clears it, and the timeline stays.
    await section.getByLabel("Severity level").selectOption("warning");
    await expect(section.getByTestId("chain-play-error")).toHaveCount(0);
    await expect(section.getByTestId("chain-play-moment")).toHaveCount(3);
    // A refused read of the offers is shown and announced by a live region, beside the selector's own alerts.
    await page.route(/\/chain-play-offers\?/, (route) =>
      route.fulfill({
        status: 500,
        contentType: "application/problem+json",
        body: JSON.stringify({ type: "about:blank", title: "Internal error", status: 500 }),
      }),
    );
    await section.getByLabel("Severity level").selectOption("info");
    await expect(section.getByTestId("chain-play-offers-error")).toHaveText(
      "Something went wrong. Try again.",
    );
    await expect(
      section.getByRole("status").filter({ hasText: "Something went wrong. Try again." }),
    ).toHaveCount(1);
    await expect(section.getByRole("button", { name: "Play", exact: true })).toBeDisabled();
    await page.unrouteAll();
  } finally {
    const cleanup = await adminApi();
    try {
      await removeRoute(cleanup, SEARCH);
    } finally {
      await cleanup.dispose();
    }
  }
});

test("a Destination no chain Pages in says so, with the link to the Escalation chains", async ({
  page,
}) => {
  await signInAdmin(page);
  // 6. The link to the Escalation chains for the Admin.
  const section = await openChains(page, ids.none);
  await expect(section.getByTestId("chain-play-none-text")).toHaveText(
    "No Escalation chain Pages in this Destination.",
  );
  await expect(section.getByRole("button", { name: "Play", exact: true })).toBeDisabled();
  await shot(page, "s238-none");
  await section.getByRole("link", { name: "Escalation chains", exact: true }).click();
  await expect(page).toHaveURL(/\/escalation-chains$/);
});

test("a Responder has no Escalation chains", async ({ page }) => {
  await signIn(page, RESPONDER, TEAM_SPEC_PASSWORD);
  await page.goto(`/destinations/${ids.crit}`);
  await expect(page.getByRole("heading", { name: CRIT, level: 1 })).toBeVisible();
  await expect(page.getByTestId("destination-test-preview")).toHaveCount(0);
  await expect(page.getByTestId("destination-chain-play")).toHaveCount(0);
});

test("the Escalation chains read in Russian, with the Russian plurals", async ({ page }) => {
  const admin = await adminApi();
  try {
    await adminLanguage(admin, "ru");
    await signInAdmin(page);
    const section = await openChains(page, ids.crit, "Тест");
    await expect(section.getByRole("heading", { name: "Цепочки эскалации" })).toBeVisible();
    await section.getByLabel("Уровень важности").selectOption("critical");
    await expect(section.getByTestId("chain-play-offer-name")).toHaveText([
      "devops · маршрут Infrastructure",
      "payments · команда payments",
    ]);
    await expect(section.getByLabel("Все цепочки")).toBeChecked();
    await expect(section.getByRole("group", { name: "Начиная с" })).toBeVisible();
    await section.getByRole("radio", { name: "Дата и время" }).check();
    await section.getByLabel("Дата и время начала").fill(await nextSaturday());
    const { answer } = await play(page, section, "Проиграть");
    await expect(section.getByTestId("chain-play-played")).toHaveText(
      `Проиграно: Пример · уровень важности: critical · начало: ${startText(answer.start, "ru")} · 3 момента`,
    );
    await expect(moment(section, "+0 мин").getByTestId("chain-play-entry")).toHaveText([
      "devops · Шаг 1 · вызвал бы @s238-ivan (дежурный команды devops, Main) обычно в тредах infra-critical и infra-notice",
      "payments · Шаг 1 · пропущен: только в рабочее время",
    ]);
    await expect(moment(section, "+10 мин").getByTestId("chain-play-entry")).toHaveText([
      "devops · Шаг 3 · позвонил бы @s238-ivan через Example Gateway по важному правилу уведомлений",
      "payments · Шаг 3 · вызвал бы @s238-petr важно в тредах infra-critical: Призыв не доставлен, у @s238-petr нет привязки к Mattermost",
    ]);
    await expect(moment(section, "+15 мин").getByTestId("chain-play-entry")).toHaveText([
      "payments · Шаг 3 · упомянул бы @s238-petr по важному правилу уведомлений в тредах infra-critical",
      "payments · Шаг 3 · Призыв не доставлен: у @s238-petr нет привязки к Mattermost",
    ]);
    await expect(moment(section, "+25 мин").getByTestId("chain-play-unclaimed-text")).toHaveText(
      "цепочки закончились: не взята в работу",
    );
    await shot(page, "s238-ru");
  } finally {
    await adminLanguage(admin, "en");
    await admin.dispose();
  }
});

test("Play shows a direct message and its earlier refusal in English and Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  await withDirectPages(
    page,
    7754,
    "telegram",
    async ({ admin, seed, login, userId, telegram }, ru) => {
      // The real Page has already failed. Only chains with a Mention in this Destination are offered (C-42.FR-7).
      if (!ru) {
        await admin.setUserNotificationRules(userId, {
          state: "custom",
          normal: [{ kind: "mention" }],
          important: [{ kind: "mention" }, { kind: "direct_message", account_link_id: telegram }],
        });
      }
      const section = await openChains(
        page,
        seed.destination("infra-notice").id,
        ru ? "Тест" : "Test",
      );
      await expect(section.getByTestId("chain-play-offer-name")).toContainText(
        seed.prefix + "-direct",
      );
      await play(page, section, ru ? "Проиграть" : "Play");
      await expect(
        section.getByTestId("chain-play-entry").filter({ hasText: "Telegram" }),
      ).toContainText(
        ru
          ? `отправит личное сообщение @${login} в Telegram (предыдущий отказ: бот заблокирован)`
          : `would send a direct message to @${login} in Telegram (earlier refusal: the bot is blocked)`,
      );
    },
  );
});

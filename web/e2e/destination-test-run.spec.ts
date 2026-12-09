// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The step-by-step test of the Destination page against `muster dev` and its fake Mattermost and Slack servers:
// Verification steps 1 to 6 of its story. The Mattermost Destination "infra-critical", whose Mention entries name the
// group devops and s237-olga, who has no Account link: "Test" → "Example", "critical" → "Start" shows "Created: Sent"
// with the request and the answer folded, the bot token masked, and "Would mention: @devops, s237-olga (has no linked
// Mattermost account)", while the fake server's Test message carries no Mention; "Next: {step}" makes each step until
// "Unresolve", and the run ends. Ivan's press on Acknowledge in the fake server shows as "A press reached Muster:
// @ivan, Acknowledge", answered privately; a Slack Destination says that its bot cannot press its own button. A fault
// of the fake server fails a step, which "Try again" makes; "End the test" ends the run and its Test messages stay. A
// run left alone past the idle timeout on the development clock answers 404 to "Next:" and the page says so and offers
// "Start"; two tabs run their own runs. A Broken Destination whose first step fails stays Broken, and its first step
// made again ends the Broken state without a reload. A Responder has no step-by-step test. No Content Security Policy
// violation.

import { expect, type Locator, type Page, test } from "@playwright/test";

import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  checkConnection,
  connectionNamed,
  ensureLocalUser,
  fakeIntegration,
  fam,
  fmm,
  notify,
  removeIntegration,
  removeNamed,
  removeRoute,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

const NAME = "infra-critical";
const SLACK = "s237-slack";
const CHANNEL = "ch-infra-critical";
const ROUTE = "s237";
const OLGA = "s237-olga";
const RESPONDER = "s237-responder";
const BOT = "musterdevbotuserfake000000";
const ALLOWED = "localhost 127.0.0.1";

const STEPS = [
  "Created",
  "New Alert",
  "Acknowledge",
  "Reminder",
  "Takeover",
  "Snooze",
  "Resolve",
  "Unresolve",
];
const EXPIRED =
  "The test ended after an hour without a step. Its Test messages stay in the Destination.";

interface FakePost {
  id: string;
  root_id: string;
  channel_id: string;
  message: string;
  props: { attachments?: { title?: string; text?: string; actions?: { id: string }[] }[] };
  edits: unknown[];
}

const ids = { mm: "", slack: "", integration: "" };

async function cleanUp(admin: Api): Promise<void> {
  await removeRoute(admin, ROUTE);
  for (const name of [NAME, SLACK]) {
    await removeNamed(admin, "/api/v1/destinations", name, "?limit=500");
  }
}

function botInChannel(on: boolean): Promise<unknown> {
  return fmm(on ? "PUT" : "DELETE", `/channels/${CHANNEL}/members/${BOT}`);
}

async function posts(): Promise<FakePost[]> {
  return (await fmm<FakePost[]>("GET", "/posts")).filter((p) => p.channel_id === CHANNEL);
}

async function lastRoot(): Promise<FakePost> {
  const root = (await posts()).filter((p) => p.root_id === "").at(-1);
  if (root === undefined) {
    throw new Error("no Root message in the fake server");
  }
  return root;
}

async function health(id: string): Promise<string> {
  const admin = await adminApi();
  try {
    return (await admin.call<{ health: { state: string } }>("GET", `/api/v1/destinations/${id}`))
      .health.state;
  } finally {
    await admin.dispose();
  }
}

test.beforeAll(async () => {
  await fmm("PUT", "/config", { allowed_untrusted_internal_connections: ALLOWED });
  await botInChannel(true);
  await fmm("DELETE", "/faults");
  const admin = await adminApi();
  try {
    await cleanUp(admin);
    await removeIntegration(admin, ROUTE);
    const mattermost = await connectionNamed(admin, "Example Mattermost");
    // The check learns the bot, whose press of the first button proves that presses reach Muster.
    await checkConnection(admin, mattermost);
    const olga = await ensureLocalUser(admin, OLGA, "responder");
    await ensureLocalUser(admin, RESPONDER, "responder");
    const mm = await admin.call<{ destination: { id: string } }>("POST", "/api/v1/destinations", {
      type: "mattermost",
      name: NAME,
      connection_id: mattermost,
      team_id: "team-dev",
      channel_id: CHANNEL,
      limiter: { limit: 200, per_seconds: 1 },
      mention_entries: [
        { target: { kind: "group", group: "devops" }, events: ["new_alert_group"] },
        { target: { kind: "user", user_id: olga }, events: ["new_alert_group"] },
      ],
    });
    ids.mm = mm.destination.id;
    const slack = await admin.call<{ destination: { id: string } }>(
      "POST",
      "/api/v1/destinations",
      {
        type: "slack",
        name: SLACK,
        connection_id: await connectionNamed(admin, "Example Slack"),
        channel_id: "C0FAKEALERTS",
        limiter: { limit: 200, per_seconds: 1 },
      },
    );
    ids.slack = slack.destination.id;
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name: ROUTE,
      matchers: [{ label: "team", op: "=", value: ROUTE }],
      group_key: ["alertname", "cluster"],
      destination_ids: [ids.mm],
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
  } finally {
    await admin.dispose();
  }
  ids.integration = await fakeIntegration(ROUTE);
  await fam("PUT", `/groups/${ROUTE}`, {
    receiver: ROUTE,
    route: "{}",
    labels: { alertname: "S237" },
  });
});

test.afterAll(async () => {
  await fmm("PUT", "/config", { allowed_untrusted_internal_connections: ALLOWED });
  await botInChannel(true);
  await fmm("DELETE", "/faults");
  const admin = await adminApi();
  try {
    await cleanUp(admin);
    await removeIntegration(admin, ROUTE);
  } finally {
    await admin.dispose();
  }
});

/** The step-by-step test of the Destination page: "Test" → "Example". */
async function openStepTest(page: Page, id: string): Promise<Locator> {
  await page.goto(`/destinations/${id}`);
  const panel = page.getByTestId("destination-test-preview");
  await panel.getByRole("tab", { name: "Test" }).click();
  await panel.getByLabel("Based on").selectOption({ label: "Example" });
  const section = page.getByTestId("destination-step-test");
  await expect(section.getByRole("heading", { name: "Step-by-step test" })).toBeVisible();
  return section;
}

/** Presses "Start" with the Severity level and waits for the first step; returns the run's id. */
async function start(page: Page, section: Locator, level = "critical"): Promise<string> {
  await section.getByLabel("Severity level").selectOption(level);
  const answered = page.waitForResponse(
    (r) => r.url().endsWith("/test-runs") && r.request().method() === "POST",
  );
  await section.getByRole("button", { name: "Start", exact: true }).click();
  const res = await answered;
  expect(res.status()).toBe(201);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the run's answer, whose id the spec uses
  const run = (await res.json()) as { id: string };
  await expect(section.getByTestId("test-run-step-title").first()).toBeVisible();
  return run.id;
}

/** Presses "Next: {step}" and waits for that step's title. */
async function next(section: Locator, step: string, outcome = "Sent"): Promise<void> {
  await section.getByRole("button", { name: `Next: ${step}` }).click();
  await expect(section.getByTestId("test-run-step-title").last()).toHaveText(`${step}: ${outcome}`);
}

test("walks the Test message of infra-critical through the eight steps, with whom each would mention", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  await signInAdmin(page);
  const section = await openStepTest(page, ids.mm);
  // 1. "Example", "critical", "Start": the first step, folded, the token masked, whom it would mention.
  await start(page, section);
  const titles = section.getByTestId("test-run-step-title");
  await expect(titles).toHaveText(["Created: Sent"]);
  await expect(section.getByTestId("test-run-source")).toHaveText(
    "Based on: Example · Severity level: critical",
  );
  const first = section.getByTestId("test-run-step").first();
  await expect(first.getByTestId("test-run-would-mention")).toHaveText(
    "Would mention: @devops, s237-olga (has no linked Mattermost account)",
  );
  await expect(first.getByTestId("test-run-request-title")).toHaveText([
    "Root message: Sent",
    "Button press: Button presses reach Muster.",
  ]);
  const message = first.getByTestId("test-run-request").first();
  const folds = message.locator("details");
  await expect(folds).toHaveCount(2);
  for (const fold of await folds.all()) {
    await expect(fold).not.toHaveAttribute("open");
  }
  await expect(message.getByTestId("rendered-header").first()).toBeHidden();
  await message.getByText("Request", { exact: true }).click();
  await expect(message.getByTestId("rendered-header").first()).toHaveText(
    "Authorization: Bearer [redacted]",
  );
  await message.getByText("Answer", { exact: true }).click();
  await expect(message.getByTestId("test-run-answer-status")).toHaveText("Response status: 201");
  expect(await page.content()).not.toContain("muster-dev-mattermost-token");
  await shot(page, "s237-created");

  // The Test message in the fake server: marked as a test, the names as plain text, no Mention.
  const root = await lastRoot();
  const attachment = root.props.attachments?.[0];
  expect(attachment?.title ?? "").toContain("🧪 Test message");
  expect(attachment?.text ?? "").toContain("Would mention: devops");
  expect(JSON.stringify(root)).not.toContain(`@${OLGA}`);
  expect(JSON.stringify(root)).not.toContain("@devops");

  // 2. Every step only when pressed, in order; "Next:" stops after the last and the run ends.
  await expect(section.getByRole("button", { name: /^Next:/ })).toHaveText("Next: New Alert");
  for (const step of STEPS.slice(1)) {
    await next(section, step);
    if (step === "New Alert") {
      // The Root message edited to two Alerts and a Thread reply.
      const after = await posts();
      expect(after.find((p) => p.id === root.id)?.edits.length ?? 0).toBe(1);
      expect(after.filter((p) => p.root_id === root.id)).toHaveLength(1);
    }
  }
  await expect(titles).toHaveText(STEPS.map((s) => `${s}: Sent`));
  await expect(section.getByRole("button", { name: /^Next:/ })).toHaveCount(0);
  await expect(section.getByTestId("test-run-ended")).toHaveText(
    "Every step was made, so the test has ended. Its Test messages stay in the Destination.",
  );
  await expect(section.getByRole("button", { name: "Start", exact: true })).toBeVisible();
  const steps = section.getByTestId("test-run-step");
  await expect(steps.nth(3).getByTestId("test-run-would-mention")).toContainText("(Owner");
  await expect(steps.nth(3).getByTestId("test-run-reply-buttons")).toContainText(
    "Buttons of the Thread reply:",
  );
  await expect(steps.nth(4).getByTestId("test-run-would-mention")).toContainText("previous Owner");
  const final = (await posts()).find((p) => p.id === root.id);
  expect(final?.edits).toHaveLength(6);
  expect((await posts()).filter((p) => p.root_id === root.id)).toHaveLength(3);
  await shot(page, "s237-all-steps");
  expect(csp).toEqual([]);
});

test("lists Ivan's press that reached Muster, and a Slack Destination says its bot cannot press", async ({
  page,
}) => {
  const csp = watchCsp(page);
  // The page clock runs with the real one, and jumps ahead so that the page reads the run for presses at once.
  await page.clock.install();
  await signInAdmin(page);
  const section = await openStepTest(page, ids.mm);
  await start(page, section);
  // 3. Ivan presses Acknowledge on the Test message in the fake Mattermost server.
  const root = await lastRoot();
  const ack = root.props.attachments?.[0]?.actions?.[0]?.id ?? "";
  await fmm("POST", "/press", { post_id: root.id, action_id: ack, user_id: "u-ivan" });
  // The next reading of the run, every 3 s (PRESS_POLL_MS).
  await page.clock.fastForward(3_000);
  const ivan = section.getByTestId("test-run-press-text").filter({ hasText: "@ivan" });
  await expect(ivan).toHaveText("A press reached Muster: @ivan, Acknowledge");
  // The bot's own press of the first button reached Muster too.
  await expect(
    section.getByTestId("test-run-press-text").filter({ hasText: "@muster-dev-bot" }),
  ).toHaveText("A press reached Muster: @muster-dev-bot, Acknowledge");
  await expect(section.getByTestId("test-run-presses-count")).toHaveText(
    "2 presses have reached Muster.",
  );
  const ephemeral = await fmm<{ user_id: string; message: string }[]>("GET", "/ephemeral");
  expect(ephemeral.filter((e) => e.user_id === "u-ivan").at(-1)?.message ?? "").toContain(
    "This is a test message; nothing was changed",
  );
  await shot(page, "s237-press");
  await section.getByRole("button", { name: "End the test" }).click();
  await expect(section.getByTestId("test-run-ended")).toBeVisible();

  // A Slack Destination: the bot cannot press its own button.
  const slack = await openStepTest(page, ids.slack);
  await start(page, slack, "warning");
  await expect(slack.getByTestId("test-run-step-title").first()).toHaveText("Created: Sent");
  await expect(slack.getByTestId("test-run-bot-cannot-press")).toHaveText(
    "Slack does not let a bot press its own button: press a button of a Test message in Slack to check that presses reach Muster.",
  );
  await expect(slack.getByTestId("test-run-presses-count")).toHaveText(
    "No press has reached Muster yet.",
  );
  await shot(page, "s237-slack");
  await slack.getByRole("button", { name: "End the test" }).click();
  await expect(slack.getByTestId("test-run-ended")).toBeVisible();
  expect(csp).toEqual([]);
});

test("a failed step offers Try again, and End the test leaves the Test messages", async ({
  page,
}) => {
  await signInAdmin(page);
  const section = await openStepTest(page, ids.mm);
  const run = await start(page, section);
  // 4. A fault of the fake server fails the edit of New Alert: the run stops there.
  const root = await lastRoot();
  await fmm("POST", "/faults", { path: `/api/v4/posts/${root.id}/patch`, status: 500, times: 1 });
  await next(section, "New Alert", "No answer or a temporary error");
  await expect(section.getByTestId("test-run-failed")).toHaveText(
    "This step failed, so the test stops here: try the step again or end the test.",
  );
  await expect(section.getByRole("button", { name: /^Next:/ })).toHaveCount(0);
  await shot(page, "s237-failed");
  await section.getByRole("button", { name: "Try again" }).click();
  await expect(section.getByTestId("test-run-step-title")).toHaveText([
    "Created: Sent",
    "New Alert: Sent",
  ]);
  await expect(section.getByRole("button", { name: "Next: Acknowledge" })).toBeEnabled();
  // "End the test": the run is gone, its Test messages stay.
  const before = (await posts()).length;
  await section.getByRole("button", { name: "End the test" }).click();
  await expect(section.getByTestId("test-run-ended")).toHaveText(
    "The test is ended. Its Test messages stay in the Destination.",
  );
  await expect(section.getByRole("button", { name: "Start", exact: true })).toBeVisible();
  const admin = await adminApi();
  try {
    const res = await admin.context.get(`/api/v1/destinations/${ids.mm}/test-runs/${run}`);
    expect(res.status()).toBe(404);
  } finally {
    await admin.dispose();
  }
  expect((await posts()).length).toBe(before);
  expect((await posts()).some((p) => p.id === root.id)).toBe(true);
});

test("a run left alone expires, and two tabs run their own runs", async ({ page }) => {
  test.setTimeout(120_000);
  await signInAdmin(page);
  const section = await openStepTest(page, ids.mm);
  await start(page, section);
  // 5. The page's reads of the run are held back, so that "Next:" is what meets the ended run.
  await page.route(/\/test-runs\/DT[0-9A-Z]+$/, (route) =>
    route.request().method() === "GET" ? route.abort() : route.fallback(),
  );
  const before = (await posts()).length;
  await advance(3660);
  await section.getByRole("button", { name: "Next: New Alert" }).click();
  await expect(section.getByTestId("test-run-ended")).toHaveText(EXPIRED);
  await expect(section.getByRole("button", { name: "Start", exact: true })).toBeVisible();
  await expect(section.getByRole("button", { name: /^Next:/ })).toHaveCount(0);
  expect((await posts()).length).toBe(before);
  await shot(page, "s237-expired");
  await page.unrouteAll();

  // Two tabs, two runs: each shows its own steps.
  const second = await page.context().newPage();
  const other = await openStepTest(second, ids.mm);
  const one = await start(page, section);
  const two = await start(second, other, "warning");
  expect(one).not.toBe(two);
  await next(section, "New Alert");
  await next(section, "Acknowledge");
  await expect(section.getByTestId("test-run-step-title")).toHaveText([
    "Created: Sent",
    "New Alert: Sent",
    "Acknowledge: Sent",
  ]);
  await expect(other.getByTestId("test-run-step-title")).toHaveText(["Created: Sent"]);
  await expect(other.getByRole("button", { name: "Next: New Alert" })).toBeEnabled();
  await next(other, "New Alert");
  await expect(section.getByTestId("test-run-step-title")).toHaveCount(3);
  await expect(other.getByTestId("test-run-source")).toHaveText(
    "Based on: Example · Severity level: warning",
  );
  await second.close();
});

test("a Broken Destination stays Broken after a failed first step and is Healthy after one that succeeds", async ({
  page,
}) => {
  test.setTimeout(120_000);
  // 6. infra-critical is Broken after a delivery without the bot in the channel.
  await botInChannel(false);
  try {
    await fam("PUT", `/groups/${ROUTE}/alerts/b1`, {
      labels: { team: ROUTE, cluster: "b1", severity: "warning" },
    });
    await notify(ids.integration, ROUTE, { reason: "first notification" });
    await expect.poll(() => health(ids.mm), { timeout: 30_000 }).toBe("broken");
    await signInAdmin(page);
    const section = await openStepTest(page, ids.mm);
    await expect(page.getByTestId("destination-health")).toHaveText("Broken");
    await page.evaluate(() => {
      document.body.dataset.notReloaded = "yes";
    });
    await start(page, section);
    await expect(section.getByTestId("test-run-step-title")).toHaveText(["Created: Refused"]);
    await expect(section.getByRole("button", { name: "Try again" })).toBeVisible();
    await expect(page.getByTestId("destination-health")).toHaveText("Broken");
    expect(await health(ids.mm)).toBe("broken");

    // The fake server takes the bot back: the first step made again ends the Broken state, without a reload.
    await botInChannel(true);
    await section.getByRole("button", { name: "Try again" }).click();
    await expect(section.getByTestId("test-run-step-title")).toHaveText(["Created: Sent"]);
    await expect(page.getByTestId("destination-health")).toHaveText("Healthy");
    await expect(page.getByTestId("broken-banner")).toHaveCount(0);
    expect(await page.evaluate(() => document.body.dataset.notReloaded)).toBe("yes");
    expect(await health(ids.mm)).toBe("healthy");
    await shot(page, "s237-healthy");
    await section.getByRole("button", { name: "End the test" }).click();
  } finally {
    await botInChannel(true);
  }
});

test("a Responder has no step-by-step test", async ({ page }) => {
  await signIn(page, RESPONDER, TEAM_SPEC_PASSWORD);
  await page.goto(`/destinations/${ids.mm}`);
  await expect(page.getByRole("heading", { name: NAME, level: 1 })).toBeVisible();
  await expect(page.getByTestId("destination-test-preview")).toHaveCount(0);
  await expect(page.getByTestId("destination-step-test")).toHaveCount(0);
  await expect(page.getByText("Step-by-step test")).toHaveCount(0);
});

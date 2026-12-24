// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Preview on real Alert Groups" of the message layout editor against `muster dev`: the Verification of its story, in
// English and in Russian. The fake Alertmanager sends the Route "Infra-msgprev" three Alert Groups — a firing
// KubernetesContainerOOMKilled of three Alerts, an acknowledged NodeDiskPressure of twelve Alerts with long node names
// and a long description, and a resolved CertificateExpiring — and the Route "Payments-msgprev" one, while the Route
// "Certificates-msgprev" takes none. The Route delivers to a Mattermost Destination, a Telegram Destination with a
// button set of its own and a Bridge Destination whose fake bridge declares a `max_body_length` of 1,000. The picker
// offers the open Alert Groups, then the resolved one, with number, title, status and Alerts; the four tabs draw the
// unsaved draft with "Blocks: N / 50 (Slack)", "Length: N / 4,096 (Telegram)" and "Shortened: …"; "Show the payload"
// scrolls inside its box; nothing is saved until "Apply to the Route", which then edits the Root message in the fake
// Mattermost server. "Find by number" renders another Route's Alert Group in this Route's layout; a Route with none
// renders the example. "Buttons as in" and the language change the render. "Send test message" posts one "🧪 Test
// message" with the unsaved layout and edits no Root message; a Viewer and a Responder have no such button. At 360 px
// the preview follows the blocks without horizontal scrolling. Last, the resolved Alert Group past
// `retention.alert_details` is offered no more and "Find by number" says so; as in alert-group-page.spec.ts its times are
// moved back 91 days instead of the shared development clock, which only moves forward and which the later specs keep
// near the real time (the story's Verification step 8 says so); the server's `details_removed` keeps it out even with the
// browser's clock behind.

import { expect, test, type Locator, type Page } from "@playwright/test";

import {
  FMM,
  FTG,
  TEAM_SPEC_PASSWORD,
  adminApi,
  alertGroupOf,
  checkConnection,
  connectionNamed,
  createRoutingRoute,
  dropRouting,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fam,
  fbr,
  notify,
  postEdits,
  removeNamed,
  resetFakeBridge,
  seedRouting,
  shot,
  signIn,
  signInAdmin,
  fixtureWrite,
  watchCsp,
  type RoutingSeed,
} from "./support";

test.describe.configure({ mode: "serial" });

const PREFIX = "msgprev";
const ROUTE = "Infra-msgprev";
const EMPTY_ROUTE = "Certificates-msgprev";
const OTHER_ROUTE = "Payments-msgprev";
const CHANNEL = "ch-infra-notice";
const TELEGRAM = "tg-msgprev";
const BRIDGE = "br-msgprev";
const VIEWER = "msgprev-vera";
const RESPONDER = "msgprev-rita";
const RU_ADMIN = "msgprev-ru";

const TELEGRAM_BOT = 123456;
const TELEGRAM_GROUP = -1001000000002;
const NONE = { everyone: "none", user_ids: [], groups: [] };
const MENTIONS = Object.fromEntries(
  ["new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent"].map(
    (k) => [k, NONE],
  ),
);
// A description of about 3,000 characters and node names of about 400: twelve Alerts listed in full pass Telegram's
// 4,096 even without the description.
const DESCRIPTION = "Disk pressure on the node: the kubelet evicts pods to reclaim space. ".repeat(
  45,
);
const NODE_TAIL = "-ephemeral-storage".repeat(22);

interface Group {
  id: string;
  number: number;
  title: string;
}

let seed: RoutingSeed;
let routeId = "";
let emptyRouteId = "";
let telegramId = "";
let bridgeId = "";
let mattermostName = "";
const groups: Record<"oom" | "disk" | "cert" | "pay", Group> = {
  oom: { id: "", number: 0, title: "" },
  disk: { id: "", number: 0, title: "" },
  cert: { id: "", number: 0, title: "" },
  pay: { id: "", number: 0, title: "" },
};

interface MattermostPost {
  id: string;
  channel_id: string;
  root_id?: string;
  message?: string;
  props?: {
    attachments?: { text?: string; fields?: { title: string; value: string }[] }[];
  };
}

async function posts(): Promise<MattermostPost[]> {
  const res = await fetch(`${FMM}/posts`);
  expect(res.ok).toBe(true);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the fake's own list of posts
  return (await res.json()) as MattermostPost[];
}

const isTest = (p: MattermostPost) => JSON.stringify(p).includes("Test message");

/** Root messages of an Alert Group in the channel of the Route's Mattermost Destination. */
async function rootPosts(title: string): Promise<MattermostPost[]> {
  return (await posts()).filter(
    (p) =>
      p.channel_id === CHANNEL &&
      !p.root_id &&
      !isTest(p) &&
      JSON.stringify(p.props ?? {}).includes(title),
  );
}

async function rootPost(title: string): Promise<MattermostPost | undefined> {
  return (await rootPosts(title))[0];
}

/** The test messages of an Alert Group in that channel. */
async function testPosts(title: string): Promise<MattermostPost[]> {
  return (await posts()).filter(
    (p) => p.channel_id === CHANNEL && isTest(p) && JSON.stringify(p).includes(title),
  );
}

interface RouteRead {
  own_message_layout: boolean;
  message_layout: unknown;
  etag: string;
}

async function readRoute(): Promise<RouteRead> {
  const admin = await adminApi();
  try {
    return await admin.call<RouteRead>("GET", `/api/v1/routes/${routeId}`);
  } finally {
    await admin.dispose();
  }
}

async function groupOf(alertname: string): Promise<Group> {
  const id = await alertGroupOf(seed.integrationId, alertname);
  const admin = await adminApi();
  try {
    const read = await admin.call<{ number: number; title: string }>(
      "GET",
      `/api/v1/alert-groups/${id}`,
    );
    return { id, number: read.number, title: read.title };
  } finally {
    await admin.dispose();
  }
}

/** One Alert of the fake Alertmanager in the seed's group. */
async function alert(
  key: string,
  labels: Record<string, string>,
  annotations: Record<string, string>,
  minutesAgo: number,
): Promise<void> {
  await fam("PUT", `/groups/${PREFIX}-routing/alerts/${key}`, {
    labels: {
      category: seed.category,
      team: seed.slugs.pay,
      system: "kubernetes",
      severity: "warning",
      cluster: "prod",
      ...labels,
    },
    annotations,
    starts_at: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
  });
}

const picker = (page: Page) => page.getByTestId("layout-group-select");
const offers = (page: Page) => picker(page).locator("option").allTextContents();
const tab = (page: Page, name: string) => page.getByRole("tab", { name, exact: true });
const panel = (page: Page) => page.getByTestId("layout-preview-panel");
const title = (page: Page) => panel(page).getByTestId("layout-title");

/** Waits until the preview shows the tab's message for the Alert Group of the number. */
async function shows(page: Page, number: number): Promise<void> {
  await expect(title(page)).toContainText(`#${number} `);
}

/** The box of the payload scrolls by itself and the page does not. */
async function payloadScrollsInside(page: Page, box: Locator): Promise<void> {
  await expect(box).toBeVisible();
  const sizes = await box.evaluate((el) => ({
    scroll: el.scrollWidth,
    client: el.clientWidth,
    right: el.getBoundingClientRect().right,
    overflow: getComputedStyle(el).overflowX,
  }));
  expect(sizes.overflow).toBe("auto");
  expect(sizes.scroll).toBeGreaterThan(sizes.client);
  expect(sizes.right).toBeLessThanOrEqual((page.viewportSize()?.width ?? 1280) + 0.5);
  await expectNoHorizontalScroll(page);
}

test.beforeAll(async () => {
  test.setTimeout(180_000);
  seed = await seedRouting(PREFIX);
  // The bot of the fake Telegram server administers the channel's discussion group, as the Telegram specs set it.
  const member = await fetch(`${FTG}/chats/${TELEGRAM_GROUP}/members/${TELEGRAM_BOT}`, {
    method: "PUT",
    body: JSON.stringify({
      status: "administrator",
      can_post_messages: true,
      can_edit_messages: true,
    }),
  });
  expect(member.ok).toBe(true);
  mattermostName = seed.destination("infra-notice").name;
  const admin = await adminApi();
  try {
    for (const name of [TELEGRAM, BRIDGE]) {
      await removeNamed(admin, "/api/v1/destinations", name, "?limit=500");
    }
    const telegram = await admin.call<{ destination: { id: string } }>(
      "POST",
      "/api/v1/destinations",
      {
        type: "telegram",
        name: TELEGRAM,
        connection_id: await connectionNamed(admin, "Example Telegram"),
        channel_id: "@muster_alerts",
        mentions: MENTIONS,
        limiter: { limit: 30, per_seconds: 1 },
        // A set of its own, which "Buttons as in" shows in place of the Organization's.
        buttons: { source: "own", items: [{ button: "acknowledge" }, { button: "resolve" }] },
      },
    );
    telegramId = telegram.destination.id;
    // The fake bridge declares a max_body_length of 1,000, which the Connection's check stores.
    await fbr("PUT", "/config", { limits: { max_body_length: 1000, edit_max_age_seconds: null } });
    const bridgeConnection = await connectionNamed(admin, "Example Bridge");
    await checkConnection(admin, bridgeConnection);
    const bridge = await admin.call<{ destination: { id: string } }>(
      "POST",
      "/api/v1/destinations",
      {
        type: "bridge",
        name: BRIDGE,
        connection_id: bridgeConnection,
        channel_id: "ch-alerts",
        mentions: MENTIONS,
        limiter: { limit: 30, per_seconds: 1 },
      },
    );
    bridgeId = bridge.destination.id;
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    const policy = profiles.items.find((p) => p.id === "paging")?.policy;
    const empty = await admin.call<{ id: string }>("POST", "/api/v1/routes", {
      name: EMPTY_ROUTE,
      matchers: [{ label: "category", op: "=", value: `${seed.category}-certs` }],
      group_key: ["alertname"],
      destination_entries: [{ destination_id: seed.destination("infra-notice").id }],
      policy,
    });
    emptyRouteId = empty.id;
    await admin.call("POST", "/api/v1/routes", {
      name: OTHER_ROUTE,
      matchers: [{ label: "category", op: "=", value: `${seed.category}-pay` }],
      group_key: ["alertname"],
      destination_entries: [{ destination_id: seed.destination("payments-notice").id }],
      policy,
    });
  } finally {
    await admin.dispose();
  }
  routeId = await createRoutingRoute(seed, ROUTE, {
    entries: [
      { destination_id: seed.destination("infra-notice").id },
      { destination_id: telegramId },
      { destination_id: bridgeId },
    ],
    deliverToTeams: false,
    groupKey: ["alertname", "system", "team"],
  });

  const oom = seed.alertName("KubernetesContainerOOMKilled");
  const disk = seed.alertName("NodeDiskPressure");
  const cert = seed.alertName("CertificateExpiring");
  const pay = seed.alertName("PaymentsLatencyHigh");
  for (let i = 1; i <= 12; i++) {
    const node = `node-${String(i).padStart(2, "0")}${NODE_TAIL}`;
    await alert(
      `${disk}-${i}`,
      { alertname: disk, node },
      { summary: "Nodes are running out of disk space", description: DESCRIPTION },
      30,
    );
  }
  for (const pod of ["checkout-api-7d9f4", "checkout-api-5b2c1", "checkout-worker-8e6a0"]) {
    await alert(
      `${oom}-${pod}`,
      { alertname: oom, namespace: "checkout", pod },
      { summary: "Container restarted for lack of memory" },
      10,
    );
  }
  await alert(`${cert}-1`, { alertname: cert }, { summary: "The certificate expires soon" }, 60);
  await alert(
    `${pay}-1`,
    { alertname: pay, category: `${seed.category}-pay` },
    { summary: "Payments answer slowly" },
    5,
  );
  await notify(seed.integrationId, `${PREFIX}-routing`, { reason: "first notification" });
  groups.oom = await groupOf(oom);
  groups.disk = await groupOf(disk);
  groups.cert = await groupOf(cert);
  groups.pay = await groupOf(pay);
  const admin2 = await adminApi();
  try {
    await admin2.call("POST", `/api/v1/alert-groups/${groups.disk.id}/acknowledge`);
  } finally {
    await admin2.dispose();
  }
  // CertificateExpiring leaves the fake Alertmanager, so that nothing fires it again, and is resolved by the Admin.
  await fam("DELETE", `/groups/${PREFIX}-routing/alerts/${cert}-1`);
  const admin3 = await adminApi();
  try {
    await admin3.call("POST", `/api/v1/alert-groups/${groups.cert.id}/resolve`);
    await expect
      .poll(
        async () =>
          (await admin3.call<{ status: string }>("GET", `/api/v1/alert-groups/${groups.cert.id}`))
            .status,
        { timeout: 30_000 },
      )
      .toBe("resolved");
  } finally {
    await admin3.dispose();
  }
  await expect
    .poll(async () => (await rootPost(groups.oom.title))?.id ?? "", { timeout: 30_000 })
    .not.toBe("");
});

test.afterAll(async () => {
  await dropRouting(PREFIX);
  const admin = await adminApi();
  try {
    for (const name of [TELEGRAM, BRIDGE]) {
      await removeNamed(admin, "/api/v1/destinations", name, "?limit=500");
    }
    await resetFakeBridge();
    await checkConnection(admin, await connectionNamed(admin, "Example Bridge"));
  } finally {
    await admin.dispose();
  }
});

test("the Admin previews the draft on real Alert Groups in the four messengers, tests it and applies it", async ({
  page,
}) => {
  test.setTimeout(300_000);
  const csp = watchCsp(page);
  await signInAdmin(page);
  const saved = await readRoute();
  expect(saved.own_message_layout).toBe(false);

  // 1. The picker: the two open Alert Groups, newest first, then the resolved one; the first in the Mattermost tab.
  await page.goto(`/routes/${routeId}/message-layout`);
  await expect(
    page.getByRole("heading", { name: "Preview on real Alert Groups", level: 2 }),
  ).toBeVisible();
  await expect
    .poll(() => offers(page))
    .toEqual([
      `#${groups.oom.number} ${groups.oom.title} · Firing · 3 Alerts`,
      `#${groups.disk.number} ${groups.disk.title} · Acknowledged · 12 Alerts`,
      `#${groups.cert.number} ${groups.cert.title} · Resolved · 1 Alert`,
    ]);
  await expect(tab(page, "Mattermost")).toHaveAttribute("aria-selected", "true");
  await shows(page, groups.oom.number);
  await expect(page.getByTestId("layout-length")).toHaveText(
    /^Length: [\d,]+ \/ 16,383 \(Mattermost\)$/,
  );
  await shot(page, "preview-1280");

  // 2. "Firing / total" and cluster, then NodeDiskPressure: both fields, "…and 7 more" and "Acknowledged by".
  await page.getByRole("button", { name: "+ field", exact: true }).click();
  const fieldsPanel = page.getByTestId("layout-fields-panel");
  await fieldsPanel.getByRole("button", { name: "Firing / total", exact: true }).click();
  await fieldsPanel.getByRole("button", { name: "cluster — e.g. prod", exact: true }).click();
  await picker(page).selectOption(groups.disk.id);
  await shows(page, groups.disk.number);
  const fields = panel(page).getByTestId("layout-fields");
  await expect(fields).toContainText("Firing / total12 / 12");
  await expect(fields).toContainText("clusterprod");
  await expect(panel(page).getByTestId("layout-alerts")).toContainText(/…and 7 more$/);
  await expect(panel(page)).toContainText("Acknowledged by");
  await expect(panel(page).getByTestId("layout-button")).not.toHaveCount(0);
  await shot(page, "preview-disk-mattermost");
  await tab(page, "Slack").click();
  await expect(panel(page).getByTestId("layout-slack")).toBeVisible();
  const blocks = page.getByTestId("layout-blocks-count");
  await expect(blocks).toHaveText(/^Blocks: \d+ \/ 50 \(Slack\)$/);
  await shot(page, "preview-disk-slack");
  await tab(page, "Telegram").click();
  await expect(panel(page).getByTestId("layout-telegram")).toBeVisible();
  await expect(page.getByTestId("layout-length")).toHaveText(
    /^Length: [\d,]+ \/ 4,096 \(Telegram\)$/,
  );
  await expect(page.getByTestId("layout-shortened")).toHaveText(
    "Shortened: the description is cut",
  );
  await shot(page, "preview-disk-telegram");
  await tab(page, "Bridge").click();
  await expect(panel(page).getByTestId("layout-json")).toContainText(
    `"number": ${groups.disk.number}`,
  );
  await expect(page.getByTestId("layout-length")).toHaveText(
    /^Length: [\d,]+ \(Bridge\), no limit$/,
  );
  // "Show the payload": the Bridge body with its layout and buttons, in a box that scrolls by itself.
  await page.getByRole("button", { name: "Show the payload" }).click();
  const payload = page.getByRole("region", { name: "The payload Bridge receives" });
  const body: unknown = JSON.parse((await payload.textContent()) ?? "");
  expect(body).toMatchObject({
    layout: { number: groups.disk.number },
    buttons: expect.any(Array),
  });
  await payloadScrollsInside(page, payload);
  await shot(page, "preview-disk-bridge-payload");
  await page.getByRole("button", { name: "Hide the payload" }).click();

  // 3. Twenty values listed: the description and the twelve Alerts are cut; without the description the Alert list
  // first. Nothing is saved.
  await page.getByTestId("layout-alerts-listed-input").fill("20");
  await tab(page, "Telegram").click();
  await expect(page.getByTestId("layout-shortened")).toHaveText(
    "Shortened: the description and 12 Alerts are cut",
  );
  await shot(page, "preview-disk-telegram-shortened");
  await page
    .getByRole("listitem")
    .filter({ has: page.getByRole("heading", { name: "Text", exact: true }) })
    .getByRole("switch", { name: "Description" })
    .click();
  await expect(page.getByTestId("layout-shortened")).toHaveText("Shortened: 12 Alerts are cut");
  expect(await readRoute()).toEqual(saved);

  // 4. "Find by number": the Alert Group of another Route, in this Route's layout and language.
  await page.getByLabel("Alert Group number").fill(String(groups.pay.number));
  await page.getByRole("button", { name: "Find by number" }).click();
  await expect(picker(page)).toHaveValue(groups.pay.id);
  await expect(picker(page).locator("option:checked")).toHaveText(
    `#${groups.pay.number} ${groups.pay.title} · Firing · 1 Alert`,
  );
  await tab(page, "Mattermost").click();
  await shows(page, groups.pay.number);
  // This Route's layout: its fields, with this Route's name in "Route".
  await expect(fields).toContainText(`Route${ROUTE}`);
  await expect(fields).toContainText("Firing / total1 / 1");
  await shot(page, "preview-find-by-number");

  // 5. "Buttons as in": the Telegram Destination's own set, then the Organization's; Russian message texts.
  await picker(page).selectOption(groups.oom.id);
  await tab(page, "Telegram").click();
  await shows(page, groups.oom.number);
  const organizationButtons = await panel(page).getByTestId("layout-button").allTextContents();
  expect(organizationButtons.length).toBeGreaterThan(2);
  await page.getByLabel("Buttons as in").selectOption(telegramId);
  await expect(panel(page).getByTestId("layout-button")).toHaveCount(2);
  await shot(page, "preview-buttons-as-telegram");
  await page.getByLabel("Buttons as in").selectOption({ label: "The Organization's set" });
  await expect(panel(page).getByTestId("layout-button")).toHaveText(organizationButtons);
  await page.getByTestId("layout-preview-language").selectOption("ru");
  await expect(title(page)).toContainText("Горит");
  await shot(page, "preview-message-in-russian");
  await page.getByTestId("layout-preview-language").selectOption("en");
  await expect(title(page)).toContainText("Firing");
  // A Bridge Destination's max_body_length of 1,000 is the Bridge tab's limit.
  await page.getByLabel("Buttons as in").selectOption(bridgeId);
  await tab(page, "Bridge").click();
  await expect(page.getByTestId("layout-length")).toHaveText(
    /^Length: [\d,]+ \/ 1,000 \(Bridge\)$/,
  );
  await shot(page, "preview-bridge-limit");

  // 6. "Send test message" to the Mattermost Destination: one test message with the unsaved layout, no Root message
  // edited, the saved layout unchanged.
  const edits = await postEdits();
  const before = (await testPosts(groups.oom.title)).length;
  await page.getByTestId("layout-test-destination").selectOption({
    label: mattermostName,
  });
  await page.getByTestId("layout-test-send").click();
  await expect(page.getByTestId("layout-test-sent")).toHaveText(`Sent to ${mattermostName}`);
  await expect(page.getByTestId("test-step").first()).toContainText("Message: Sent");
  await expect.poll(async () => (await testPosts(groups.oom.title)).length).toBe(before + 1);
  const sent = (await testPosts(groups.oom.title)).at(-1);
  expect(JSON.stringify(sent)).toContain("🧪");
  expect(sent?.props?.attachments?.[0]?.fields?.map((f) => `${f.title}=${f.value}`)).toEqual(
    expect.arrayContaining(["Firing / total=3 / 3", "cluster=prod"]),
  );
  expect(await postEdits()).toBe(edits);
  expect(await readRoute()).toEqual(saved);
  await shot(page, "preview-test-message");

  // 7. "Apply to the Route": the open Root message in the fake Mattermost server takes the layout.
  const original = await rootPost(groups.oom.title);
  const rootId = original?.id ?? "";
  expect(rootId).not.toBe("");
  const patches = await postEdits(rootId);
  const old = original?.props?.attachments?.[0];
  expect(old?.text).not.toContain("Firing / total");
  expect((old?.fields ?? []).map((f) => f.title)).not.toContain("Firing / total");
  await page.getByTestId("layout-apply").click();
  await expect(page.getByTestId("layout-unsaved")).toHaveCount(0);
  // The original test request uses the field grid. The active Compact
  // renders the selected information in order within its attachment text.
  await expect
    .poll(async () => (await rootPost(groups.oom.title))?.props?.attachments?.[0]?.text, {
      timeout: 20_000,
    })
    .toContain("Firing / total: 3 / 3\ncluster: prod");
  const roots = await rootPosts(groups.oom.title);
  expect(roots.map((post) => post.id)).toEqual([rootId]);
  expect(await postEdits(rootId)).toBe(patches + 1);
  const attachment = roots[0]?.props?.attachments?.[0];
  expect(attachment?.fields ?? []).toHaveLength(0);
  expect(attachment?.text?.match(/Firing \/ total: 3 \/ 3/g)).toHaveLength(1);
  expect(attachment?.text?.match(/cluster: prod/g)).toHaveLength(1);
  expect((await readRoute()).own_message_layout).toBe(true);
  await shot(page, "preview-applied");

  // A Route with no Alert Group renders the example, marked "Example".
  await page.goto(`/routes/${emptyRouteId}/message-layout`);
  await expect(picker(page)).toHaveValue("example");
  await expect(picker(page).locator("option")).toHaveText(["Example"]);
  await expect(page.getByTestId("layout-preview-example")).toHaveText("Example");
  await expect(panel(page).getByTestId("layout-mattermost")).toBeVisible();
  await shot(page, "preview-example");
  expect(csp).toEqual([]);
});

test("a Viewer and a Responder: no preview and no test message", async ({ browser }) => {
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, VIEWER, "viewer");
    await ensureLocalUser(admin, RESPONDER, "responder");
  } finally {
    await admin.dispose();
  }
  for (const login of [VIEWER, RESPONDER]) {
    const context = await browser.newContext();
    try {
      const page = await context.newPage();
      await signIn(page, login, TEAM_SPEC_PASSWORD);
      await page.goto(`/routes/${routeId}/message-layout`);
      await expect(page.getByTestId("layout-preview-denied")).toHaveText(
        "The preview needs the Permission to preview templates.",
      );
      await expect(page.getByTestId("layout-test-send")).toHaveCount(0);
      await expect(page.getByRole("button", { name: "Send test message" })).toHaveCount(0);
      await shot(page, `preview-${login}`);
      await page.getByRole("link", { name: "Open Message profile for this Route" }).click();
      await expect(page.getByTestId("profile-editor")).toBeVisible();
      await expect(page.getByTestId("profile-test")).toHaveCount(0);
      await expect(page.getByTestId("profile-save")).toHaveCount(0);
      await expect(
        page.getByText("Preview requires access to the draft and template previews."),
      ).toBeVisible();
      await page.getByRole("link", { name: "Open message layout" }).click();
      await expect(page.getByTestId("layout-preview-denied")).toBeVisible();
    } finally {
      await context.close();
    }
  }
});

test("in Russian at 1280 and 360 px: the preview follows the draft, applies, and fits a phone", async ({
  browser,
}) => {
  test.setTimeout(240_000);
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, RU_ADMIN, "admin");
  } finally {
    await admin.dispose();
  }
  for (const width of [1280, 360]) {
    const context = await browser.newContext({ viewport: { width, height: 800 } });
    try {
      const page = await context.newPage();
      const csp = watchCsp(page);
      await signIn(page, RU_ADMIN, TEAM_SPEC_PASSWORD);
      await page.goto("/profile");
      await page.getByLabel(/^(Language|Язык)$/).selectOption("ru");
      await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      await page.goto(`/routes/${routeId}/message-layout`);
      await expect(
        page.getByRole("heading", { name: "Превью на реальных группах алертов", level: 2 }),
      ).toBeVisible();
      await expect
        .poll(() => offers(page))
        .toEqual([
          `#${groups.oom.number} ${groups.oom.title} · Горит · 3 алерта`,
          `#${groups.disk.number} ${groups.disk.title} · Подтверждена · 12 алертов`,
          `#${groups.cert.number} ${groups.cert.title} · Закрыта · 1 алерт`,
        ]);
      await expect(page.getByTestId("layout-length")).toHaveText(
        /^Длина: [\d\s]+ \/ 16\s383 \(Mattermost\)$/,
      );
      if (width === 1280) {
        // Two Alert Groups and the four tabs; the draft renders before it is saved; then it is applied.
        await picker(page).selectOption(groups.disk.id);
        await shows(page, groups.disk.number);
        for (const name of ["Slack", "Мост", "Mattermost", "Telegram"]) {
          await tab(page, name).click();
          await expect(tab(page, name)).toHaveAttribute("aria-selected", "true");
          await expect(page.getByTestId("layout-length")).toBeVisible();
        }
        await expect(page.getByTestId("layout-blocks-count")).toHaveCount(0);
        // The layout applied in English hides the description and lists twenty values.
        await expect(page.getByTestId("layout-shortened")).toHaveText(
          "Сокращено: отрезано 12 алертов",
        );
        await page
          .getByRole("listitem")
          .filter({ has: page.getByRole("heading", { name: "Текст", exact: true }) })
          .getByRole("switch", { name: "Описание", exact: true })
          .click();
        await expect(page.getByTestId("layout-shortened")).toHaveText(
          "Сокращено: отрезано описание и 12 алертов",
        );
        await shot(page, "preview-ru-1280");
        // The Root message follows the layout applied in English, without the description.
        await expect
          .poll(async () => JSON.stringify((await rootPost(groups.disk.title))?.props ?? {}), {
            timeout: 20_000,
          })
          .not.toContain("Disk pressure on the node");
        await page.getByTestId("layout-apply").click();
        await expect(page.getByTestId("layout-unsaved")).toHaveCount(0);
        await expect
          .poll(async () => JSON.stringify((await rootPost(groups.disk.title))?.props ?? {}), {
            timeout: 20_000,
          })
          .toContain("Disk pressure on the node");
        await shot(page, "preview-ru-applied-1280");
      } else {
        // At 360 px the preview follows the blocks, nothing scrolls sideways, the payload scrolls in its box.
        const blocksBox = await page.getByTestId("layout-blocks").boundingBox();
        const paneBox = await page.getByTestId("message-layout-preview-pane").boundingBox();
        expect(paneBox?.y ?? 0).toBeGreaterThanOrEqual(
          (blocksBox?.y ?? 0) + (blocksBox?.height ?? 0) - 0.5,
        );
        expect(paneBox?.width ?? 0).toBeGreaterThan(300);
        await expectNoHorizontalScroll(page);
        await picker(page).selectOption(groups.disk.id);
        await tab(page, "Telegram").click();
        await expect(panel(page).getByTestId("layout-telegram")).toBeVisible();
        await shows(page, groups.disk.number);
        await page.getByRole("button", { name: "Показать содержимое" }).click();
        await payloadScrollsInside(
          page,
          page.getByRole("region", { name: "Содержимое, которое получает Telegram" }),
        );
        await page.getByTestId("layout-test-message").scrollIntoViewIfNeeded();
        await expect(page.getByTestId("layout-test-send")).toHaveText(
          "Отправить тестовое сообщение",
        );
        await expectNoHorizontalScroll(page);
        await shot(page, "preview-ru-360");
      }
      expect(csp).toEqual([]);
    } finally {
      await context.close();
    }
  }
});

test("a resolved Alert Group past retention.alert_details is offered no more", async ({ page }) => {
  // The resolved Alert Group as 91 days old, past retention.alert_details (90 days).
  await fixtureWrite(
    `UPDATE alert_groups SET created_at = created_at - interval '91 days',
       resolved_at = resolved_at - interval '91 days', last_changed_at = last_changed_at - interval '91 days'
     WHERE public_id = $1`,
    [groups.cert.id],
  );
  // The server marks it: a lookup by its number gives details_removed.
  const admin = await adminApi();
  try {
    const found = await admin.call<{ items: { id: string; details_removed?: boolean }[] }>(
      "GET",
      `/api/v1/alert-groups?number=${groups.cert.number}`,
    );
    expect(found.items.find((g) => g.id === groups.cert.id)?.details_removed).toBe(true);
  } finally {
    await admin.dispose();
  }
  // The browser runs two days behind, as it does behind a development clock moved ahead: the bound of its resolved list
  // still lets the Alert Group in, and only the server's details_removed keeps it out of the picker.
  await page.clock.setSystemTime(Date.now() - 2 * 24 * 60 * 60 * 1000);
  await signInAdmin(page);
  await page.goto(`/routes/${routeId}/message-layout`);
  await expect
    .poll(() => offers(page))
    .toEqual([
      `#${groups.oom.number} ${groups.oom.title} · Firing · 3 Alerts`,
      `#${groups.disk.number} ${groups.disk.title} · Acknowledged · 12 Alerts`,
    ]);
  await shows(page, groups.oom.number);
  await page.getByLabel("Alert Group number").fill(String(groups.cert.number));
  await page.getByRole("button", { name: "Find by number" }).click();
  await expect(page.getByTestId("layout-find-message")).toHaveText(
    "No Alert Group with this number keeps its details",
  );
  await expect(picker(page)).toHaveValue(groups.oom.id);
  await shows(page, groups.oom.number);
  await shot(page, "preview-past-retention");
});

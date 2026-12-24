// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The message layout editor of a Route against `muster dev`: the Verification of its story, in English and in Russian.
// The fake Alertmanager sends twelve firing KubernetesContainerOOMKilled Alerts of one Alert Group (cluster prod, a pod
// each) to the Route "Infra-msglay", whose Destination posts the Root message in the fake Mattermost server. Routes →
// the Route → "Message" → "Message layout" opens the page with its header, hint and blocks; "+ field" adds "Firing /
// total" and the label cluster, offered with its example value; a chip is removed; the Alert list moves up with "Move
// up" from the keyboard and by its drag handle; the description and the other links are hidden; "Apply to the Route"
// saves it, which the API reads back and the Root message shows. Ten fields make "+ field" unavailable with the limit
// named; "Up to {N} values" refuses 21 before a save and lists three values and "9 more firing" at 3. A save elsewhere
// makes "Apply" a 412 with "Reload the Route", which drops the draft; leaving with changes asks first. "Reset to
// default" goes back to Muster's default and keeps "Labels in the message". On a Route with a Root message template the
// blocks it renders say so and link to its editor, and "Remove the template" goes in one save with the layout, one
// Audit log row. A Viewer reads the same blocks; at 360 px nothing scrolls sideways; in Russian the texts and the Audit
// log row "Макет сообщения". No Content Security Policy violation.

import { expect, test, type Locator, type Page } from "@playwright/test";

import {
  FMM,
  TEAM_SPEC_PASSWORD,
  adminApi,
  alertGroupOf,
  dropRouting,
  createRoutingRoute,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fam,
  notify,
  seedRouting,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
  type RoutingSeed,
} from "./support";

test.describe.configure({ mode: "serial" });

const PREFIX = "msglay";
const CHANNEL = "ch-infra-notice";
const ROUTE = "Infra-msglay";
const VIEWER = "msglay-vera";
const RU_ADMIN = "msglay-ru";

let seed: RoutingSeed;
let routeId = "";
let alertname = "";
let original: MattermostPost;
let groupLink = "";
let started = "";

interface Attachment {
  title: string;
  title_link: string;
  text: string;
  fields?: { title: string; value: string }[];
}

interface MattermostPost {
  id: string;
  channel_id: string;
  root_id: string;
  message: string;
  props?: { attachments?: Attachment[] };
  edits: unknown[];
}

/** All roots, so a replacement post cannot pass as an edit of the first. */
async function roots(): Promise<MattermostPost[]> {
  const res = await fetch(`${FMM}/posts`);
  expect(res.ok).toBe(true);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the fake's own list of posts
  const posts = (await res.json()) as MattermostPost[];
  return posts.filter(
    (p) =>
      p.channel_id === CHANNEL && !p.root_id && JSON.stringify(p.props ?? {}).includes(alertname),
  );
}

// Active Compact keeps information in block order in the attachment text.
// TestRouteMessageLayoutRender uses legacyLayouts to exercise the older grid.
const summary = "**Container restarted for lack of memory**";
const description = "A container went over its memory limit.";

function alerts(limit: number) {
  const pods = Array.from(
    { length: limit },
    (_, i) => "checkout-api-" + String(i + 1).padStart(2, "0"),
  );
  return ["pod: " + pods.join(", "), `[${12 - limit} more firing](${groupLink})`];
}

function defaultFields() {
  return ["Severity: warning", "Route: " + ROUTE, "Teams: " + seed.slugs.pay, started];
}

/** One Quiet edit of the same Root message for each separately observed change. */
async function edited(count: number, expected: string[]) {
  await expect
    .poll(
      async () =>
        (await roots()).map((post) => {
          const attachment = post.props?.attachments?.[0];
          return {
            id: post.id,
            edits: post.edits.length,
            mentions: post.message,
            title: attachment?.title,
            link: attachment?.title_link,
            grid: attachment?.fields ?? [],
            lines: attachment?.text.split("\n"),
          };
        }),
      { timeout: 15_000 },
    )
    .toEqual([
      {
        id: original.id,
        edits: original.edits.length + count,
        mentions: "",
        title: original.props?.attachments?.[0]?.title,
        link: groupLink,
        grid: [],
        lines: expected,
      },
    ]);
}

interface RouteRead {
  name: string;
  matchers: unknown[];
  group_key: string[];
  policy: { templates: Record<string, string | null> } & Record<string, unknown>;
  own_message_layout: boolean;
  own_message_labels: boolean;
  message_labels: string[];
  message_layout: {
    order: string[];
    fields: { field: string; label?: string }[];
    show_description: boolean;
    show_links: boolean;
    alerts_listed: number;
  };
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

/** Saves the Route through the API, as another tab would, with the changes given. */
async function saveElsewhere(change: (route: RouteRead) => Record<string, unknown>): Promise<void> {
  const admin = await adminApi();
  try {
    const route = await admin.call<RouteRead>("GET", `/api/v1/routes/${routeId}`);
    await admin.call(
      "PUT",
      `/api/v1/routes/${routeId}`,
      {
        name: route.name,
        matchers: route.matchers,
        group_key: route.group_key,
        policy: route.policy,
        ...change(route),
      },
      { "If-Match": route.etag },
    );
  } finally {
    await admin.dispose();
  }
}

const row = (page: Page, name: string): Locator =>
  page.getByRole("listitem").filter({ has: page.getByRole("heading", { name, exact: true }) });
const blocks = (page: Page) =>
  page
    .getByTestId("layout-block")
    .evaluateAll((els) => els.map((e) => e.getAttribute("data-block")));
const chips = (page: Page) =>
  page.getByTestId("layout-field").evaluateAll((els) => els.map((e) => e.getAttribute("data-key")));

/** Waits until the editor has nothing unsaved after "Apply to the Route". */
async function applied(page: Page): Promise<void> {
  await page.getByTestId("layout-apply").click();
  await expect(page.getByTestId("layout-unsaved")).toHaveCount(0);
  await expect(page.getByTestId("layout-apply")).toBeDisabled();
}

test.beforeAll(async () => {
  test.setTimeout(120_000);
  seed = await seedRouting(PREFIX);
  alertname = seed.alertName("KubernetesContainerOOMKilled");
  routeId = await createRoutingRoute(seed, ROUTE, {
    entries: [{ destination_id: seed.destination("infra-notice").id }],
    deliverToTeams: false,
    groupKey: ["alertname", "system", "team"],
  });
  // Twelve firing Alerts of one Alert Group, with the labels "+ field" offers.
  for (let i = 1; i <= 12; i++) {
    const pod = `checkout-api-${String(i).padStart(2, "0")}`;
    await fam("PUT", `/groups/${PREFIX}-routing/alerts/${alertname}-${pod}`, {
      labels: {
        alertname,
        category: seed.category,
        team: seed.slugs.pay,
        system: "kubernetes",
        severity: "warning",
        namespace: "checkout",
        cluster: "prod",
        pod,
      },
      annotations: {
        summary: "Container restarted for lack of memory",
        description: "A container went over its memory limit.",
      },
    });
  }
  await notify(seed.integrationId, `${PREFIX}-routing`, { reason: "first notification" });
  const groupId = await alertGroupOf(seed.integrationId, alertname);
  await expect.poll(roots, { timeout: 30_000 }).toHaveLength(1);
  const [post] = await roots();
  const attachment = post?.props?.attachments?.[0];
  if (!post || !attachment) throw new Error("Missing Compact Root message");
  original = post;
  groupLink = attachment.title_link;
  expect(groupLink).toMatch(new RegExp("/alert-groups/" + groupId + "$"));
  expect(attachment.title).toContain(alertname);
  const first = attachment.text.split("\n");
  expect(first.slice(0, 3)).toEqual([summary, description, expect.stringMatching(/^Started: .+/)]);
  started = first[2] ?? "";
  expect(first).toEqual([
    summary,
    description,
    started,
    `system: kubernetes · team: ${seed.slugs.pay} · namespace: checkout`,
    ...alerts(5),
  ]);
});

test.afterAll(async () => {
  await dropRouting(PREFIX);
});

test("the Admin edits, applies and resets the message layout of a Route", async ({ page }) => {
  test.setTimeout(240_000);
  const csp = watchCsp(page);
  await signInAdmin(page);

  // 1. Routes → the Route → "Message" → "Message layout".
  await page
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: "Routes" })
    .click();
  await page.locator(`[data-route-link="${routeId}"]`).click();
  await page
    .getByTestId("route-message-layout")
    .getByRole("link", { name: "Message layout" })
    .click();
  await expect(page).toHaveURL(new RegExp(`/routes/${routeId}/message-layout$`));
  await expect(
    page.getByRole("heading", { name: `Message layout · Route ${ROUTE}`, level: 1 }),
  ).toBeVisible();
  await expect(page.getByTestId("message-layout-hint")).toHaveText(
    "Applies to every Destination of the Route",
  );
  await expect(page.getByTestId("layout-source")).toHaveText("Muster's default");
  await expect(page.getByTestId("layout-blocks").getByRole("heading", { level: 3 })).toHaveText([
    "#N title and the status as a word",
    "Fields",
    "Text",
    "Key labels",
    // "Labels in the message", in place under Key labels.
    "Labels in the message",
    "Alert list",
    "Notices",
    "Assignees / Acknowledged by",
    "Buttons — the set of each Destination",
    "Links",
  ]);
  expect(await blocks(page)).toEqual(["fields", "text", "labels", "alerts"]);
  await expect(page.getByTestId("layout-field")).toHaveText([
    /^Severity/,
    /^Route/,
    /^Teams/,
    /^Started/,
  ]);
  for (const name of ["Fields", "Text", "Key labels", "Alert list"]) {
    await expect(row(page, name).getByRole("switch", { name, exact: true })).toBeChecked();
    await expect(row(page, name).getByTestId("layout-block-handle")).toBeVisible();
  }
  await expect(page.getByTestId("layout-fields-hint")).toHaveText(
    "In Mattermost, fields in a Message profile follow the block order. Fields in the attachment grid always appear below the text.",
  );
  await expect(page.getByText("Open in Muster — always shown", { exact: true })).toBeVisible();
  // "Labels in the message" sit in place under Key labels, once.
  await expect(row(page, "Key labels").getByTestId("message-labels")).toBeVisible();
  await expect(page.getByTestId("message-labels")).toHaveCount(1);
  await shot(page, "message-layout-1280");

  // 2. "+ field" → "Firing / total", then the label cluster with its example value; a chip is removed.
  await page.getByRole("button", { name: "+ field", exact: true }).click();
  const panel = page.getByTestId("layout-fields-panel");
  await panel.getByRole("button", { name: "Firing / total", exact: true }).click();
  await expect(
    panel.getByRole("button", { name: "cluster — e.g. prod", exact: true }),
  ).toBeVisible();
  await shot(page, "message-layout-add-field");
  await panel.getByRole("button", { name: "cluster — e.g. prod", exact: true }).click();
  expect(await chips(page)).toEqual([
    "severity",
    "route",
    "teams",
    "started",
    "firing_total",
    "label:cluster",
  ]);
  // Each field once: the catalogue's "Firing / total" is unavailable and cluster is not offered again.
  await expect(panel.getByRole("button", { name: "Firing / total", exact: true })).toBeDisabled();
  await expect(panel.getByRole("button", { name: /^cluster — / })).toHaveCount(0);
  await page.getByRole("button", { name: "Remove Teams", exact: true }).click();
  expect(await chips(page)).toEqual([
    "severity",
    "route",
    "started",
    "firing_total",
    "label:cluster",
  ]);

  // The Alert list moves above Key labels with "Move up" from the keyboard, then above Text by its handle.
  await row(page, "Alert list").getByRole("button", { name: "Move up", exact: true }).focus();
  await page.keyboard.press("Enter");
  expect(await blocks(page)).toEqual(["fields", "text", "alerts", "labels"]);
  await expect(
    row(page, "Alert list").getByRole("button", { name: "Move up", exact: true }),
  ).toBeFocused();
  await row(page, "Alert list")
    .getByTestId("layout-block-handle")
    .dragTo(row(page, "Text").getByRole("heading", { name: "Text", exact: true }), {
      targetPosition: { x: 4, y: 2 },
    });
  await expect.poll(() => blocks(page)).toEqual(["fields", "alerts", "text", "labels"]);
  await row(page, "Text").getByRole("switch", { name: "Description" }).click();
  await page.getByRole("switch", { name: "Other links" }).click();
  await expect(page.getByTestId("layout-unsaved")).toHaveText("Unsaved changes");

  // 3. "Apply to the Route": nothing unsaved; the API reads the layout back; the Root message shows the fields.
  await applied(page);
  await expect(page.getByTestId("layout-source")).toHaveText("The Route's own layout");
  const saved = await readRoute();
  expect({
    o: saved.own_message_layout,
    order: saved.message_layout.order,
    d: saved.message_layout.show_description,
  }).toEqual({ o: true, order: ["fields", "alerts", "text", "labels"], d: false });
  expect(saved.message_layout.show_links).toBe(false);
  const fields = [
    "Severity: warning",
    "Route: " + ROUTE,
    started,
    "Firing / total: 12 / 12",
    "cluster: prod",
  ];
  // The Alert list precedes the summary. No description or other links.
  await edited(1, [
    ...fields,
    ...alerts(5),
    summary,
    `system: kubernetes · team: ${seed.slugs.pay} · namespace: checkout`,
  ]);

  // 4. Ten fields: "+ field" unavailable with the limit named. "Up to 21" is refused before a save; 3 lists three.
  await page.getByRole("button", { name: "+ field", exact: true }).click();
  await panel.getByRole("button", { name: "Teams", exact: true }).click();
  for (const label of ["pod", "namespace", "system", "team"]) {
    await panel.getByRole("button", { name: new RegExp(`^${label} — e\\.g\\. `) }).click();
  }
  expect(await chips(page)).toHaveLength(10);
  // Unavailable but focusable: the focus is on it after the tenth field, and it names the limit.
  const addField = page.getByRole("button", { name: "+ field", exact: true });
  await expect(addField).toHaveAttribute("aria-disabled", "true");
  await expect(addField).toBeFocused();
  await expect(addField).toHaveAccessibleDescription(
    "At most 10 fields: remove one to add another.",
  );
  await expect(page.getByTestId("layout-fields-limit")).toHaveText(
    "At most 10 fields: remove one to add another.",
  );
  await expect(panel).toHaveCount(0);
  const values = page.getByTestId("layout-alerts-listed-input");
  await values.fill("21");
  await expect(page.getByTestId("layout-alerts-listed-error")).toHaveText(
    "Enter a whole number from 1 to 20.",
  );
  await expect(page.getByTestId("layout-apply")).toBeDisabled();
  await shot(page, "message-layout-limits");
  await values.fill("3");
  await expect(page.getByRole("spinbutton", { name: "Up to 3 values", exact: true })).toBeVisible();
  await applied(page);
  expect((await readRoute()).message_layout.alerts_listed).toBe(3);
  const tenFields = [
    ...fields,
    "Teams: " + seed.slugs.pay,
    "pod: 12 values",
    "namespace: checkout",
    "system: kubernetes",
    "team: " + seed.slugs.pay,
  ];
  await edited(2, [...tenFields, ...alerts(3), summary]);

  // 5. A save elsewhere, then "Apply" here: 412, "Reload the Route" drops the draft and shows the other layout.
  await page.getByRole("switch", { name: "Other links" }).click();
  await saveElsewhere((r) => ({
    own_message_layout: true,
    message_layout: { ...r.message_layout, alerts_listed: 4 },
  }));
  await page.getByTestId("layout-apply").click();
  const stale = page.getByTestId("layout-stale");
  await expect(stale).toBeVisible();
  await expect(stale.getByRole("button", { name: "Reload the Route" })).toBeVisible();
  await shot(page, "message-layout-412");
  await stale.getByRole("button", { name: "Reload the Route" }).click();
  await expect(stale).toHaveCount(0);
  await expect(page.getByTestId("layout-alerts-listed-input")).toHaveValue("4");
  await edited(3, [...tenFields, ...alerts(4), summary]);
  await expect(page.getByRole("switch", { name: "Other links" })).not.toBeChecked();
  await expect(page.getByTestId("layout-unsaved")).toHaveCount(0);
  // Leaving with changes asks first.
  await row(page, "Text").getByRole("switch", { name: "Summary" }).click();
  await page.getByRole("link", { name: ROUTE, exact: true }).click();
  const leave = page.getByRole("dialog", { name: "Leave without applying?" });
  await expect(leave).toBeVisible();
  await shot(page, "message-layout-leave");
  await leave.getByRole("button", { name: "Stay", exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/routes/${routeId}/message-layout$`));
  await row(page, "Text").getByRole("switch", { name: "Summary" }).click();
  await expect(page.getByTestId("layout-unsaved")).toHaveCount(0);

  // 6. "Reset to default": Muster's default with the four fields of C-29; "Labels in the message" unchanged.
  const labelsBefore = (await readRoute()).message_labels;
  await page.getByTestId("layout-reset").click();
  await expect(page.getByTestId("layout-source")).toHaveText("Muster's default");
  await expect.poll(() => chips(page)).toEqual(["severity", "route", "teams", "started"]);
  expect(await blocks(page)).toEqual(["fields", "text", "labels", "alerts"]);
  const reset = await readRoute();
  expect(reset.own_message_layout).toBe(false);
  expect(reset.own_message_labels).toBe(false);
  expect(reset.message_labels).toEqual(labelsBefore);
  await edited(4, [
    ...defaultFields(),
    summary,
    description,
    "system: kubernetes · namespace: checkout",
    ...alerts(5),
  ]);
  await shot(page, "message-layout-reset");
  expect(csp).toEqual([]);
});

test("a Route with a Root message template: the blocks it renders, and its removal in one save", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  await saveElsewhere((r) => ({
    policy: {
      ...r.policy,
      templates: { ...r.policy.templates, root_message: "Custom body for {{ .AlertGroup.Title }}" },
    },
  }));
  // A successful legacy Root template still uses Mattermost's field grid.
  await expect
    .poll(
      async () =>
        (await roots()).map((post) => {
          const attachment = post.props?.attachments?.[0];
          return {
            id: post.id,
            edits: post.edits.length,
            body: attachment?.text,
            fields: attachment?.fields?.map((field) => field.title + ": " + field.value),
          };
        }),
      { timeout: 15_000 },
    )
    .toEqual([
      {
        id: original.id,
        edits: original.edits.length + 5,
        body: expect.stringContaining("Custom body for " + alertname),
        fields: defaultFields(),
      },
    ]);
  await signInAdmin(page);
  await page.goto(`/routes/${routeId}/message-layout`);
  await expect(page.getByTestId("layout-blocks")).toBeVisible();
  for (const name of ["Text", "Key labels", "Alert list"]) {
    const note = row(page, name).getByTestId("layout-templated");
    await expect(note).toContainText("Rendered by the Route's template");
    await expect(note.getByRole("link", { name: "Open the template" })).toHaveAttribute(
      "href",
      `/routes/${routeId}#route-message-root_message-title`,
    );
    await expect(note.getByRole("button", { name: "Remove the template" })).toBeVisible();
  }
  await expect(row(page, "Fields").getByTestId("layout-templated")).toHaveCount(0);
  await shot(page, "message-layout-template");

  // The link opens the template's editor on the Route's page.
  await row(page, "Text").getByRole("link", { name: "Open the template" }).click();
  await expect(page).toHaveURL(new RegExp(`/routes/${routeId}#route-message-root_message-title$`));
  await expect(page.getByTestId("template-root_message")).toBeInViewport();
  await page.goBack();
  await expect(page.getByTestId("layout-blocks")).toBeVisible();

  // "Remove the template" and a moved block, then one save.
  await row(page, "Alert list").getByRole("button", { name: "Remove the template" }).click();
  await expect(page.getByTestId("layout-template-removed")).toContainText(
    "The Route's Root message template is removed when you apply the layout.",
  );
  await expect(page.getByTestId("layout-templated")).toHaveCount(0);
  await row(page, "Alert list").getByRole("button", { name: "Move up", exact: true }).click();
  await applied(page);
  const route = await readRoute();
  expect(route.policy.templates.root_message).toBeNull();
  expect(route.own_message_layout).toBe(true);
  expect(route.message_layout.order).toEqual(["fields", "text", "alerts", "labels"]);
  await edited(6, [
    ...defaultFields(),
    summary,
    description,
    ...alerts(5),
    "system: kubernetes · namespace: checkout",
  ]);

  // One Audit log row names both.
  const admin = await adminApi();
  try {
    const log = await admin.call<{
      items: { action: string; diff?: { pointer: string }[] }[];
    }>("GET", `/api/v1/audit-log?resource_type=route&resource_id=${routeId}&action=route.updated`);
    const last = log.items[0];
    expect(last?.diff?.map((d) => d.pointer)).toEqual(
      expect.arrayContaining(["/message_layout", "/policy/templates/root_message"]),
    );
    const both = log.items.filter((i) =>
      ["/message_layout", "/policy/templates/root_message"].every((p) =>
        i.diff?.some((d) => d.pointer === p),
      ),
    );
    expect(both).toHaveLength(1);
  } finally {
    await admin.dispose();
  }
  await page.goto(
    `/admin/audit-log?action=route.updated&resource_type=route&resource_id=${routeId}`,
  );
  const diff = page.getByTestId("audit-diff").first();
  await expect(diff).toContainText("Message layout:");
  await expect(diff).toContainText("Root message template:");
  await shot(page, "message-layout-audit");
  expect(csp).toEqual([]);
});

test("a Viewer reads the layout; 360 px and Russian", async ({ browser }) => {
  test.setTimeout(180_000);
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, VIEWER, "viewer");
    await ensureLocalUser(admin, RU_ADMIN, "admin");
  } finally {
    await admin.dispose();
  }

  // 8. A Viewer: the same blocks read-only, no switch, handle or button; at 360 px nothing scrolls sideways.
  for (const width of [1280, 360]) {
    const context = await browser.newContext({ viewport: { width, height: 800 } });
    try {
      const page = await context.newPage();
      const csp = watchCsp(page);
      await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);
      await page.goto(`/routes/${routeId}/message-layout`);
      await expect(
        page.getByRole("heading", { name: `Message layout · Route ${ROUTE}`, level: 1 }),
      ).toBeVisible();
      await expect(page.getByTestId("layout-source")).toHaveText("The Route's own layout");
      expect(await blocks(page)).toEqual(["fields", "text", "alerts", "labels"]);
      await expect(page.getByTestId("layout-block-state")).toHaveText([
        "shown",
        "shown",
        "shown",
        "shown",
      ]);
      await expect(page.getByRole("switch")).toHaveCount(0);
      await expect(page.getByTestId("layout-block-handle")).toHaveCount(0);
      await expect(page.getByTestId("layout-blocks").getByRole("button")).toHaveCount(0);
      await expect(page.getByTestId("layout-apply")).toHaveCount(0);
      await expect(page.getByTestId("layout-reset")).toHaveCount(0);
      await expect(page.getByTestId("layout-alerts-listed")).toHaveText("Up to 5 values");
      await expectNoHorizontalScroll(page);
      if (width === 360) {
        // The blocks fill the width.
        const box = await page.getByTestId("layout-blocks").boundingBox();
        expect(box?.width ?? 0).toBeGreaterThan(300);
      }
      await shot(page, `message-layout-viewer-${width}`);
      expect(csp).toEqual([]);
    } finally {
      await context.close();
    }
  }

  // Russian, 360 px and 1280 px: the texts, the editor and the Audit log row "Макет сообщения".
  for (const width of [360, 1280]) {
    const context = await browser.newContext({ viewport: { width, height: 800 } });
    try {
      const page = await context.newPage();
      const csp = watchCsp(page);
      await signIn(page, RU_ADMIN, TEAM_SPEC_PASSWORD);
      await page.goto("/profile");
      await page.getByLabel(/^(Language|Язык)$/).selectOption("ru");
      await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      await page.goto(`/routes/${routeId}`);
      await page
        .getByTestId("route-message-layout")
        .getByRole("link", { name: "Макет сообщения" })
        .click();
      await expect(
        page.getByRole("heading", { name: `Макет сообщения · маршрут ${ROUTE}`, level: 1 }),
      ).toBeVisible();
      await expect(page.getByTestId("message-layout-hint")).toHaveText(
        "Применяется ко всем местам доставки маршрута",
      );
      await expect(page.getByTestId("layout-blocks").getByRole("heading", { level: 2 })).toHaveText(
        "Блоки сверху вниз",
      );
      for (const name of ["Поля", "Текст", "Ключевые метки", "Список алертов"]) {
        await expect(row(page, name).getByRole("switch", { name, exact: true })).toBeChecked();
        await expect(
          row(page, name).getByRole("button", { name: "Выше", exact: true }),
        ).toBeVisible();
      }
      await expect(page.getByTestId("layout-apply")).toHaveText("Применить к маршруту");
      await expect(page.getByTestId("layout-reset")).toHaveText("Сбросить к умолчанию");
      await expect(page.getByTestId("layout-fields-hint")).toHaveText(
        "В Mattermost поля профиля сообщений следуют порядку блоков. Поля в таблице вложения всегда идут под текстом.",
      );
      await expect(page.getByRole("switch", { name: "Прочие ссылки" })).toBeVisible();
      await expect(
        page.getByRole("spinbutton", { name: "До 5 значений", exact: true }),
      ).toBeVisible();
      await page.getByRole("button", { name: "+ поле", exact: true }).click();
      await expect(
        page.getByTestId("layout-fields-panel").getByRole("button", { name: "Горят / всего" }),
      ).toBeVisible();
      await expect(
        page.getByTestId("layout-blocks").getByRole("heading", { name: "Пометки", exact: true }),
      ).toBeVisible();
      await expectNoHorizontalScroll(page);
      await shot(page, `message-layout-ru-${width}`);
      if (width === 1280) {
        // The Verification in Russian: a field, the Alert list up from the keyboard, the description off, "Apply",
        // the layout read back from the API, then "Reset to default".
        await page
          .getByTestId("layout-fields-panel")
          .getByRole("button", { name: "Горят / всего", exact: true })
          .click();
        expect(await chips(page)).toEqual([
          "severity",
          "route",
          "teams",
          "started",
          "firing_total",
        ]);
        await row(page, "Список алертов")
          .getByRole("button", { name: "Выше", exact: true })
          .focus();
        await page.keyboard.press("Enter");
        expect(await blocks(page)).toEqual(["fields", "alerts", "text", "labels"]);
        await row(page, "Текст").getByRole("switch", { name: "Описание", exact: true }).click();
        await expect(page.getByTestId("layout-unsaved")).toHaveText("Есть неприменённые изменения");
        await applied(page);
        await expect(page.getByTestId("layout-source")).toHaveText("Свой макет маршрута");
        const ruSaved = await readRoute();
        expect({
          o: ruSaved.own_message_layout,
          order: ruSaved.message_layout.order,
          d: ruSaved.message_layout.show_description,
          fields: ruSaved.message_layout.fields.map((f) => f.field),
        }).toEqual({
          o: true,
          order: ["fields", "alerts", "text", "labels"],
          d: false,
          fields: ["severity", "route", "teams", "started", "firing_total"],
        });
        await shot(page, "message-layout-ru-applied-1280");
        await page.getByTestId("layout-reset").click();
        await expect(page.getByTestId("layout-source")).toHaveText("Макет Muster по умолчанию");
        await expect.poll(() => chips(page)).toEqual(["severity", "route", "teams", "started"]);
        expect((await readRoute()).own_message_layout).toBe(false);
        await shot(page, "message-layout-ru-reset-1280");
      }
      if (width === 360) {
        await page.goto(
          `/admin/audit-log?action=route.updated&resource_type=route&resource_id=${routeId}`,
        );
        await expect(page.getByTestId("audit-diff").first()).toContainText("Макет сообщения:");
        await expectNoHorizontalScroll(page);
        await shot(page, "message-layout-audit-ru-360");
      }
      expect(csp).toEqual([]);
    } finally {
      await context.close();
    }
  }
});

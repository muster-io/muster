// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The editor of whole Notification rule sequences in the profile against `muster dev`: the Verification of its story
// (C-41.AC-1 to AC-5, AC-8, AC-9). A Responder with a confirmed contact at the demo "Example Gateway" builds the
// important rule Mention, wait 3 minutes, call, wait 10 minutes, call, reads its preview and saves it as custom; an
// important Page of an Escalation step then Mentions them at once and calls the fake gateway after 3 and 13 minutes of
// the development clock. The checks of the limits, the warnings and "Merge the waits", a refusal of the server at its
// pointer, two gateways with a contact at one, a call whose gateway was deleted, a call of the Organization's rules
// without a contact, a stale If-Match from another tab, rules equal to the Organization's, the leave confirmation, no
// gateway at all, and the texts in Russian.

import {
  type APIRequestContext,
  type Locator,
  type Page,
  expect,
  request,
  test,
} from "@playwright/test";

import {
  APP,
  BRIDGE_SECOND_TOKEN,
  BRIDGE_URL,
  GATEWAY_NAME,
  SUBPIXEL,
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  checkConnection,
  confirmContact,
  createChain,
  dropRouting,
  ensureGateway,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fbr,
  linkMattermost,
  openProfile,
  removeChains,
  removeConnection,
  seedRouting,
  shot,
  signIn,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

const KEY = "nre";
const PETR = "nre-petr";
const OLGA = "nre-olga";
const PHONE = "+10000000071";
const BACKUP_PHONE = "+10000000072";
const MASKED = "+1000*****71";
const BACKUP = "Backup Gateway";
const DEFAULTS = {
  normal: [{ kind: "mention" }],
  important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
};
const BUILT = [
  "At once: a Mention in the Thread",
  `After 3 min: a call to ${MASKED} through ${GATEWAY_NAME}`,
  "After 13 min: the call again",
];
const STOPS =
  "Stops as soon as someone acknowledges, snoozes or resolves the Alert Group, or the chain stops or starts over";
const FIRST_SAVE =
  "Your rules will no longer follow the Organization's rules. 'Reset to the Organization's rules' brings that back.";

let gatewayId = "";
let petrId = "";
let olgaId = "";

interface Rules {
  state: string;
  etag: string;
  normal: { kind: string; gateway_id?: string; wait_seconds?: number }[];
  important: { kind: string; gateway_id?: string; wait_seconds?: number }[];
}

/** A web session of a person through the API, with its CSRF token, which answers refusals as they are. */
async function session(login: string): Promise<{ ctx: APIRequestContext; csrf: string }> {
  const ctx = await request.newContext({ baseURL: APP });
  const res = await ctx.post("/api/v1/sessions", { data: { login, password: TEAM_SPEC_PASSWORD } });
  expect(res.status()).toBe(201);
  const body: unknown = await res.json();
  const csrf =
    typeof body === "object" && body !== null && "csrf_token" in body ? body.csrf_token : "";
  return { ctx, csrf: typeof csrf === "string" ? csrf : "" };
}

/** The person's rules as `GET /me/notification-rules` reads them. */
async function myRules(login: string): Promise<Rules> {
  const { ctx } = await session(login);
  try {
    const res = await ctx.get("/api/v1/me/notification-rules");
    expect(res.ok()).toBe(true);
    const rules: Rules = await res.json();
    return rules;
  } finally {
    await ctx.dispose();
  }
}

/** Sends the person's rules past the editor, at the version read, and returns the status and the body. */
async function putMyRules(login: string, body: unknown): Promise<{ status: number; text: string }> {
  const { ctx, csrf } = await session(login);
  try {
    const read = await ctx.get("/api/v1/me/notification-rules");
    const res = await ctx.put("/api/v1/me/notification-rules", {
      data: body,
      headers: { "X-CSRF-Token": csrf, "If-Match": read.headers().etag ?? "" },
    });
    return { status: res.status(), text: await res.text() };
  } finally {
    await ctx.dispose();
  }
}

async function openEditor(page: Page): Promise<Locator> {
  const section = page.getByTestId("notification-rules-section");
  await section.getByRole("button", { name: "Edit sequences" }).click();
  const editor = section.getByTestId("notification-rules-editor");
  await expect(editor).toBeVisible();
  return editor;
}

async function signInToEditor(page: Page, login: string): Promise<Locator> {
  await signIn(page, login, TEAM_SPEC_PASSWORD);
  await openProfile(page);
  return openEditor(page);
}

const ruleOf = (editor: Locator, name: "normal" | "important") =>
  editor.getByTestId(`editor-${name}`);
const actionAt = (rule: Locator, i: number) => rule.getByTestId("rule-action").nth(i);
const moments = (rule: Locator) => rule.getByTestId("preview-moment");
const saveOf = (editor: Locator) => editor.getByRole("button", { name: "Save", exact: true });

async function setKind(rule: Locator, i: number, kind: "mention" | "call" | "wait") {
  await rule.getByRole("combobox", { name: `Action ${i + 1}`, exact: true }).selectOption(kind);
}

async function setMinutes(rule: Locator, i: number, minutes: number) {
  await actionAt(rule, i).getByRole("spinbutton").fill(String(minutes));
}

async function addAction(rule: Locator) {
  await rule.getByRole("button", { name: "Add action", exact: true }).click();
}

/** Every select of the editor stays inside its rule, however long its options, and the page does not scroll sideways. */
async function selectsFit(page: Page, editor: Locator): Promise<void> {
  for (const name of ["normal", "important"] as const) {
    const rule = ruleOf(editor, name);
    const card = await rule.boundingBox();
    const selects = rule.locator("select");
    expect(await selects.count()).toBeGreaterThan(0);
    for (const select of await selects.all()) {
      const box = await select.boundingBox();
      if (card === null || box === null) {
        throw new Error("the editor is not laid out");
      }
      expect(box.x).toBeGreaterThanOrEqual(card.x - SUBPIXEL);
      expect(box.x + box.width).toBeLessThanOrEqual(card.x + card.width + SUBPIXEL);
    }
  }
  await expectNoHorizontalScroll(page);
}

async function hasConfirmedContact(userId: string, connectionId: string): Promise<boolean> {
  const admin = await adminApi();
  try {
    const list = await admin.call<{ items: { connection: { id: string }; confirmed: boolean }[] }>(
      "GET",
      `/api/v1/users/${userId}/gateway-contacts`,
    );
    return list.items.some((c) => c.confirmed && c.connection.id === connectionId);
  } finally {
    await admin.dispose();
  }
}

/** A second Notification gateway: the fake bridge's second bot, declaring only the role gateway. */
async function createBackupGateway(): Promise<string> {
  const admin = await adminApi();
  try {
    await removeConnection(admin, BACKUP);
    await fbr("PUT", "/config", { token: BRIDGE_SECOND_TOKEN, roles: ["gateway"] });
    const created = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
      type: "bridge",
      name: BACKUP,
      base_url: BRIDGE_URL,
      bot_token: BRIDGE_SECOND_TOKEN,
      event_delivery: "poll",
      proxy: { enabled: false },
      limiter: { limit: 10, per_seconds: 1 },
    });
    await checkConnection(admin, created.id);
    return created.id;
  } finally {
    await admin.dispose();
  }
}

test.beforeAll(async () => {
  const admin = await adminApi();
  try {
    gatewayId = await ensureGateway(admin);
    await removeConnection(admin, BACKUP);
    await admin.setNotificationRules(DEFAULTS);
    petrId = await ensureLocalUser(admin, PETR, "responder");
    olgaId = await ensureLocalUser(admin, OLGA, "responder");
    await admin.setUserNotificationRules(petrId, { state: "organization" });
    await admin.setUserNotificationRules(olgaId, { state: "organization" });
  } finally {
    await admin.dispose();
  }
  if (!(await hasConfirmedContact(petrId, gatewayId))) {
    await confirmContact(PETR, gatewayId, PHONE);
  }
});

test.afterAll(async () => {
  await fbr("PUT", "/config", { token: BRIDGE_SECOND_TOKEN, roles: null });
  const admin = await adminApi();
  try {
    await admin.setNotificationRules(DEFAULTS);
    await removeConnection(admin, BACKUP);
    await ensureGateway(admin);
    await dropRouting(KEY);
    await removeChains(admin, `${KEY}-`);
  } finally {
    await admin.dispose();
  }
});

test("builds the important rule Mention, wait 3, call, wait 10, call with its preview and saves it as custom", async ({
  page,
}) => {
  const csp = watchCsp(page);
  const editor = await signInToEditor(page, PETR);
  const normal = ruleOf(editor, "normal");
  const important = ruleOf(editor, "important");
  await expect(normal.getByRole("heading", { name: "Normal", exact: true })).toBeVisible();
  await expect(important.getByRole("heading", { name: "Important", exact: true })).toBeVisible();
  // Both rules start from the rules in effect, the Organization's.
  await expect(normal.getByTestId("rule-action")).toHaveCount(1);
  await expect(important.getByTestId("rule-action")).toHaveCount(3);
  await expect(moments(important)).toHaveText([
    "At once: a Mention in the Thread",
    "After 5 min: the Mention again",
  ]);
  await expect(
    normal.getByRole("heading", { name: "What happens when you are Paged normally" }),
  ).toBeVisible();
  await expect(editor.getByTestId("rules-first-save")).toHaveText(FIRST_SAVE);

  await setMinutes(important, 1, 3);
  await setKind(important, 2, "call");
  await addAction(important);
  await setKind(important, 3, "wait");
  await setMinutes(important, 3, 10);
  await addAction(important);
  await setKind(important, 4, "call");
  await expect(important.getByTestId("rule-action-moment")).toHaveText([
    "At once",
    "After 3 min",
    "After 13 min",
  ]);
  await expect(
    important.getByRole("heading", { name: "What happens when you are Paged importantly" }),
  ).toBeVisible();
  await expect(moments(important)).toHaveText(BUILT);
  await expect(important.getByTestId("preview-stops")).toHaveText(STOPS);
  // One gateway: no choice of it; a person's rules have no "Managed by" marker.
  await expect(editor.getByText("Call through", { exact: true })).toHaveCount(0);
  await expect(editor).not.toContainText("Managed by");
  await expect(editor.getByTestId("rules-first-save")).toHaveText(FIRST_SAVE);
  await shot(page, "rules-editor-built");

  await saveOf(editor).click();
  await expect(editor).toHaveCount(0);
  const section = page.getByTestId("notification-rules-section");
  await expect(section.getByTestId("rules-custom")).toContainText(
    "These rules are custom: they were set by you, through the API or by an Admin.",
  );
  await expect(section.getByTestId("rule-important")).toHaveText(
    `Important: a Mention in the Thread, then a call to ${PHONE} after 3 minutes, then a call to ${PHONE} after 10 minutes.`,
  );
  const read = await myRules(PETR);
  expect({ s: read.state, i: read.important.map((a) => a.kind) }).toEqual({
    s: "custom",
    i: ["mention", "wait", "call", "wait", "call"],
  });
  expect(csp).toEqual([]);
});

test("an important Page Mentions at once and calls through the gateway after 3 and 13 minutes", async () => {
  test.setTimeout(240_000);
  const seed = await seedRouting(KEY);
  const admin = await adminApi();
  try {
    await linkMattermost(PETR, seed.connectionId, "petr", "u-petr");
    const chain = await createChain(admin, `${KEY}-page`, null, [
      { kind: "page_people", user_ids: [petrId], importance: "important" },
      { kind: "wait", wait_seconds: 3600 },
    ]);
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name: `${KEY}-route`,
      matchers: [{ label: "category", op: "=", value: seed.category }],
      group_key: ["alertname"],
      destination_entries: [
        { destination_id: seed.destination("infra-notice").id, severity_condition: "any" },
      ],
      chain_entries: [{ chain_id: chain, severity_condition: "any" }],
      deliver_to_teams: false,
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
    const alertname = seed.alertName("Paged");
    const calls = async () => {
      const sent = await fbr<{ contact: string; text: string }[]>("GET", "/notifications");
      return sent.filter((n) => n.contact === PHONE && n.text.includes(alertname)).length;
    };
    const pages = async () => {
      const runs = await admin.call<{
        items: {
          steps: {
            pages: { kind: string; people: { user: { login?: string }; outcome: string }[] }[];
          }[];
        }[];
      }>("GET", `/api/v1/escalation-chains/${chain}/runs`);
      return (runs.items[0]?.steps[0]?.pages ?? []).map(
        (p) => `${p.kind}:${p.people.map((x) => `${x.user.login}=${x.outcome}`).join(",")}`,
      );
    };
    await seed.fire([{ alertname, team: seed.slugs.pay, severity: "warning" }]);
    // At once: the Mention in the Thread, delivered to the linked Mattermost account; no call yet.
    await expect.poll(pages, { timeout: 60_000 }).toEqual([`mention:${PETR}=delivered`]);
    expect(await calls()).toBe(0);
    // After 3 minutes: the call through the fake gateway.
    await advance(180);
    await expect.poll(calls, { timeout: 90_000 }).toBe(1);
    await expect
      .poll(pages, { timeout: 60_000 })
      .toEqual([`mention:${PETR}=delivered`, `call:${PETR}=delivered`]);
    // After 13 minutes: the call again.
    await advance(600);
    await expect.poll(calls, { timeout: 90_000 }).toBe(2);
  } finally {
    await admin.dispose();
    await dropRouting(KEY);
    const cleaner = await adminApi();
    try {
      await removeChains(cleaner, `${KEY}-`);
    } finally {
      await cleaner.dispose();
    }
  }
});

test("checks the limits, warns about waits, and shows a refusal of the server at its pointer", async ({
  page,
}) => {
  const editor = await signInToEditor(page, PETR);
  const normal = ruleOf(editor, "normal");
  const save = saveOf(editor);
  await expect(editor.getByTestId("rules-first-save")).toHaveCount(0);
  await expect(moments(ruleOf(editor, "important"))).toHaveText(BUILT);

  // At 10 actions "Add action" is unavailable.
  for (let i = 1; i < 10; i++) {
    await addAction(normal);
  }
  await expect(normal.getByTestId("rule-action")).toHaveCount(10);
  await expect(normal.getByRole("button", { name: "Add action", exact: true })).toBeDisabled();
  await expect(normal.getByTestId("rule-full")).toHaveText(
    "A rule has at most 10 actions, waits included.",
  );
  await expect(
    normal.getByRole("button", { name: "Add action after action 1", exact: true }),
  ).toBeDisabled();
  // A wait of 0 or 61 minutes.
  await setKind(normal, 1, "wait");
  for (const minutes of [0, 61]) {
    await setMinutes(normal, 1, minutes);
    await expect(actionAt(normal, 1).getByTestId("rule-action-problems")).toHaveText(
      "A wait is 1 to 60 minutes.",
    );
    await expect(save).toBeDisabled();
  }
  await setMinutes(normal, 1, 60);
  await expect(save).toBeEnabled();
  // Without a Mention or a call.
  await normal.getByRole("button", { name: "Remove: action 1", exact: true }).click();
  for (let i = 0; i < 8; i++) {
    await normal.getByRole("button", { name: "Remove: action 2", exact: true }).click();
  }
  await expect(normal.getByTestId("rule-action")).toHaveCount(1);
  await expect(normal.getByTestId("rule-problem")).toHaveText("A rule needs a Mention or a call.");
  await expect(save).toBeDisabled();
  await shot(page, "rules-editor-problems");

  // A wait at the end warns and saves; two waits in a row warn, 20 and 30 merge into 50, 40 and 30 do not.
  await setKind(normal, 0, "mention");
  await addAction(normal);
  await setKind(normal, 1, "wait");
  await expect(actionAt(normal, 1).getByTestId("rule-action-warning")).toHaveText(
    "A wait at the end does nothing",
  );
  await expect(save).toBeEnabled();
  await setMinutes(normal, 1, 20);
  await addAction(normal);
  await setKind(normal, 2, "wait");
  await setMinutes(normal, 2, 30);
  await addAction(normal);
  await expect(actionAt(normal, 2).getByTestId("rule-action-warning")).toHaveText(
    "Two waits in a row add upMerge the waits",
  );
  await actionAt(normal, 2).getByRole("button", { name: "Merge the waits" }).click();
  await expect(normal.getByTestId("rule-action")).toHaveCount(3);
  await expect(actionAt(normal, 1).getByRole("spinbutton")).toHaveValue("50");
  await expect(moments(normal)).toHaveText([
    "At once: a Mention in the Thread",
    "After 50 min: the Mention again",
  ]);
  await setMinutes(normal, 1, 40);
  await normal.getByRole("button", { name: "Add action after action 2", exact: true }).click();
  await setKind(normal, 2, "wait");
  await setMinutes(normal, 2, 30);
  await expect(actionAt(normal, 2).getByTestId("rule-action-warning")).toHaveText(
    "Two waits in a row add up",
  );
  await expect(normal.getByRole("button", { name: "Merge the waits" })).toHaveCount(0);
  await expect(save).toBeEnabled();
  await shot(page, "rules-editor-warnings");
  await save.click();
  await expect(editor).toHaveCount(0);
  const read = await myRules(PETR);
  expect(read.normal).toEqual([
    expect.objectContaining({ kind: "mention" }),
    expect.objectContaining({ kind: "wait", wait_seconds: 2400 }),
    expect.objectContaining({ kind: "wait", wait_seconds: 1800 }),
    expect.objectContaining({ kind: "mention" }),
  ]);

  // A request that bypasses the editor with a wait of 61 minutes gets 422 at /important/1/wait_seconds.
  const direct = await putMyRules(PETR, {
    state: "custom",
    normal: DEFAULTS.normal,
    important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 3660 }, { kind: "mention" }],
  });
  expect(direct.status).toBe(422);
  expect(direct.text).toContain('"pointer":"/important/1/wait_seconds"');
  expect(direct.text).toContain('"code":"out_of_range"');
  // The editor shows it at that action when it sends it: the request is changed past the editor's checks.
  await page.route("**/api/v1/me/notification-rules", async (route) => {
    const req = route.request();
    if (req.method() !== "PUT") {
      await route.continue();
      return;
    }
    const body: { important: unknown[] } = req.postDataJSON();
    body.important[1] = { kind: "wait", wait_seconds: 3660 };
    await route.continue({ postData: JSON.stringify(body) });
  });
  const again = await openEditor(page);
  await addAction(ruleOf(again, "normal"));
  await saveOf(again).click();
  const refused = actionAt(ruleOf(again, "important"), 1);
  await expect(refused.getByTestId("rule-action-problems")).toHaveText(
    "A wait is 1 to 60 minutes.",
  );
  await expect(saveOf(again)).toBeDisabled();
  await page.unrouteAll();
  await again.getByRole("button", { name: "Cancel" }).click();
  await expect(again).toHaveCount(0);
});

test("two gateways offer only the one with a contact; a call whose gateway was deleted stays and saves", async ({
  page,
  browser,
}) => {
  test.setTimeout(150_000);
  const backupId = await createBackupGateway();
  const editor = await signInToEditor(page, PETR);
  const normal = ruleOf(editor, "normal");
  await addAction(normal);
  const last = (await normal.getByTestId("rule-action").count()) - 1;
  await setKind(normal, last, "call");
  // The visible label is "Call through"; the select is named by its action.
  await expect(actionAt(normal, last).getByText("Call through", { exact: true })).toBeVisible();
  const through = normal.getByRole("combobox", {
    name: `Call through: action ${last + 1}`,
    exact: true,
  });
  await expect(through).toHaveValue(gatewayId);
  await expect(through.locator("option")).toHaveText([
    GATEWAY_NAME,
    `${BACKUP} — Confirm your contact for calls and SMS below first.`,
  ]);
  await expect(through.locator("option").nth(1)).toBeDisabled();
  await selectsFit(page, editor);
  await shot(page, "rules-editor-two-gateways");
  await editor.getByRole("button", { name: "Cancel" }).click();

  // A call through the second gateway is saved, then the gateway is deleted.
  await confirmContact(PETR, backupId, BACKUP_PHONE);
  const stored = await putMyRules(PETR, {
    state: "custom",
    normal: DEFAULTS.normal,
    important: [{ kind: "mention" }, { kind: "call", gateway_id: backupId }],
  });
  expect(stored.status, stored.text).toBe(200);
  const admin = await adminApi();
  try {
    await admin.call("DELETE", `/api/v1/connections/${backupId}`);
  } finally {
    await admin.dispose();
  }
  await page.reload();
  const reopened = await openEditor(page);
  const important = ruleOf(reopened, "important");
  await expect(actionAt(important, 1).getByTestId("rule-action-unavailable")).toHaveText(
    "unavailable: the Notification gateway was deleted",
  );
  await expect(moments(important)).toHaveText([
    "At once: a Mention in the Thread and a call that reaches nobody: the Notification gateway was deleted",
  ]);
  await shot(page, "rules-editor-gateway-deleted");
  await addAction(ruleOf(reopened, "normal"));
  await expect(saveOf(reopened)).toBeEnabled();
  await saveOf(reopened).click();
  await expect(reopened).toHaveCount(0);
  const read = await myRules(PETR);
  expect(read.state).toBe("custom");
  expect(read.important).toEqual([
    expect.objectContaining({ kind: "mention" }),
    expect.objectContaining({ kind: "call", gateway_id: backupId }),
  ]);
  // A second call through the deleted gateway is refused.
  const second = await putMyRules(PETR, {
    state: "custom",
    normal: DEFAULTS.normal,
    important: [
      { kind: "mention" },
      { kind: "call", gateway_id: backupId },
      { kind: "call", gateway_id: backupId },
    ],
  });
  expect(second.status).toBe(422);
  expect(second.text).toContain('"pointer":"/important/2/gateway_id"');

  // A person who follows the Organization's rules, whose important rule calls where they have no contact.
  const setup = await adminApi();
  try {
    await setup.setNotificationRules({
      normal: DEFAULTS.normal,
      important: [{ kind: "mention" }, { kind: "call", gateway_id: gatewayId }],
    });
  } finally {
    await setup.dispose();
  }
  const context = await browser.newContext();
  try {
    const olga = await context.newPage();
    const olgaEditor = await signInToEditor(olga, OLGA);
    const olgaImportant = ruleOf(olgaEditor, "important");
    await expect(actionAt(olgaImportant, 1).getByTestId("rule-action-problems")).toHaveText(
      "Confirm your contact for calls and SMS below first.",
    );
    await expect(moments(olgaImportant)).toHaveText([
      "At once: a Mention in the Thread and a call that reaches nobody: no confirmed contact for calls and SMS",
    ]);
    await expect(saveOf(olgaEditor)).toBeDisabled();
    await shot(olga, "rules-editor-organization-call");
    // Without a contact the call option reads its reason, the longest option, in English and in Russian at 1280 px.
    await expect(ruleOf(olgaEditor, "normal").locator("option[value=call]")).toHaveText(
      "Call through a Notification gateway — Confirm your contact for calls and SMS below first.",
    );
    await selectsFit(olga, olgaEditor);
    await olga.getByLabel("Language").selectOption("ru");
    try {
      await expect(ruleOf(olgaEditor, "normal").locator("option[value=call]")).toHaveText(
        "Звонок через шлюз оповещений — Сначала подтвердите контакт для звонков/SMS ниже.",
      );
      await selectsFit(olga, olgaEditor);
      await shot(olga, "rules-editor-organization-call-ru");
    } finally {
      await olga.getByLabel(/^(Language|Язык)$/).selectOption("en");
    }
    await expect(saveOf(olgaEditor)).toBeDisabled();
    await olgaImportant.getByRole("button", { name: "Remove: action 2", exact: true }).click();
    await expect(saveOf(olgaEditor)).toBeEnabled();
    await olgaEditor.getByRole("button", { name: "Cancel" }).click();
  } finally {
    await context.close();
    const restore = await adminApi();
    try {
      await restore.setNotificationRules(DEFAULTS);
    } finally {
      await restore.dispose();
    }
  }
});

test("a save from another tab, rules equal to the Organization's, Reset, and leaving with unsaved edits", async ({
  page,
}) => {
  test.setTimeout(150_000);
  const start = await putMyRules(PETR, {
    state: "custom",
    normal: [{ kind: "mention" }, { kind: "mention" }],
    important: [{ kind: "mention" }],
  });
  expect(start.status, start.text).toBe(200);
  const editor = await signInToEditor(page, PETR);
  await addAction(ruleOf(editor, "normal"));
  const edited = await ruleOf(editor, "normal").getByTestId("rule-action").count();
  expect(edited).toBe(3);
  // Another tab of the same session saves first.
  const other = await page.context().newPage();
  try {
    await other.goto("/profile");
    const otherEditor = await openEditor(other);
    await addAction(ruleOf(otherEditor, "important"));
    await saveOf(otherEditor).click();
    await expect(otherEditor).toHaveCount(0);
  } finally {
    await other.close();
  }
  await saveOf(editor).click();
  await expect(editor.getByTestId("rules-stale")).toContainText(
    "The rules changed in the meantime. They are shown as they are now; try again.",
  );
  await expect(editor.getByTestId("rules-current-important")).toHaveText(
    "Important: 2 Mentions in the Thread at the same time.",
  );
  await expect(ruleOf(editor, "normal").getByTestId("rule-action")).toHaveCount(edited);
  await shot(page, "rules-editor-stale");
  await saveOf(editor).click();
  await expect(editor).toHaveCount(0);
  let read = await myRules(PETR);
  expect(read.normal).toHaveLength(edited);
  expect(read.important.map((a) => a.kind)).toEqual(["mention"]);

  // Rules edited to equal the Organization's: the note and Reset; saved anyway, they stay after the Organization's
  // rules change.
  const equal = await openEditor(page);
  const normal = ruleOf(equal, "normal");
  while ((await normal.getByTestId("rule-action").count()) > 1) {
    await normal.getByRole("button", { name: "Remove: action 2", exact: true }).click();
  }
  await setKind(normal, 0, "mention");
  const important = ruleOf(equal, "important");
  await addAction(important);
  await setKind(important, 1, "wait");
  await setMinutes(important, 1, 5);
  await addAction(important);
  await expect(equal.getByTestId("rules-equal")).toHaveText(
    "These are the Organization's rules. Saved here, they will no longer follow its changes.",
  );
  await expect(
    equal.getByRole("button", { name: "Reset to the Organization's rules" }),
  ).toBeVisible();
  await shot(page, "rules-editor-equal");
  await saveOf(equal).click();
  await expect(equal).toHaveCount(0);
  read = await myRules(PETR);
  expect(read.state).toBe("custom");
  const admin = await adminApi();
  try {
    await admin.setNotificationRules({
      normal: DEFAULTS.normal,
      important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 120 }, { kind: "mention" }],
    });
    read = await myRules(PETR);
    expect(read.state).toBe("custom");
    expect(read.important).toEqual([
      expect.objectContaining({ kind: "mention" }),
      expect.objectContaining({ kind: "wait", wait_seconds: 300 }),
      expect.objectContaining({ kind: "mention" }),
    ]);
    const section = page.getByTestId("notification-rules-section");
    await section.getByRole("button", { name: "Reset to the Organization's rules" }).click();
    await expect(section.getByRole("radio", { name: "As in the Organization" })).toBeChecked();
    read = await myRules(PETR);
    expect(read.state).toBe("organization");
    expect(read.important.map((a) => a.wait_seconds ?? 0)).toEqual([0, 120, 0]);
  } finally {
    await admin.setNotificationRules(DEFAULTS);
    await admin.dispose();
  }

  // Leaving the profile with unsaved edits asks first.
  const leaving = await openEditor(page);
  await addAction(ruleOf(leaving, "normal"));
  const nav = page.getByRole("navigation", { name: "Main" });
  await nav.getByRole("link", { name: "Alert Groups", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Leave without saving?" });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText("Your changes to the Notification rules are not saved.");
  await shot(page, "rules-editor-leave");
  await dialog.getByRole("button", { name: "Stay" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page).toHaveURL(/\/profile$/);
  await expect(ruleOf(leaving, "normal").getByTestId("rule-action")).toHaveCount(2);
  await nav.getByRole("link", { name: "Alert Groups", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Leave", exact: true }).click();
  await expect(page).toHaveURL(/\/alert-groups/);
  read = await myRules(PETR);
  expect(read.state).toBe("organization");
});

test("without a Notification gateway the call is unavailable with its reason", async ({ page }) => {
  const admin = await adminApi();
  try {
    await admin.setUserNotificationRules(petrId, { state: "organization" });
    await removeConnection(admin, GATEWAY_NAME);
    const editor = await signInToEditor(page, PETR);
    const option = ruleOf(editor, "normal").locator("option[value=call]");
    await expect(option).toHaveText(
      "Call through a Notification gateway — Unavailable: a Notification gateway is needed (a bridge for calls and SMS)",
    );
    await expect(option).toBeDisabled();
    await expect(editor.getByTestId("gateway-unavailable")).toContainText(
      "Unavailable: a Notification gateway is needed (a bridge for calls and SMS)",
    );
    await shot(page, "rules-editor-no-gateway");
  } finally {
    gatewayId = await ensureGateway(admin);
    await admin.dispose();
  }
});

test("reads in Russian, with its plurals", async ({ page }) => {
  const admin = await adminApi();
  try {
    await admin.setUserNotificationRules(petrId, { state: "organization" });
  } finally {
    await admin.dispose();
  }
  await signIn(page, PETR, TEAM_SPEC_PASSWORD);
  await openProfile(page);
  await page.getByLabel("Language").selectOption("ru");
  try {
    const section = page.getByTestId("notification-rules-section");
    await section.getByRole("button", { name: "Редактировать цепочки" }).click();
    const editor = section.getByTestId("notification-rules-editor");
    const normal = ruleOf(editor, "normal");
    const important = ruleOf(editor, "important");
    await expect(normal.getByRole("heading", { name: "Обычное", exact: true })).toBeVisible();
    await expect(important.getByRole("heading", { name: "Важное", exact: true })).toBeVisible();
    await expect(
      important.getByRole("heading", { name: "Что произойдёт, когда вас вызовут важно" }),
    ).toBeVisible();
    await expect(moments(important)).toHaveText([
      "Сразу: упоминание в треде",
      "Через 5 мин: снова упоминание",
    ]);
    await expect(important.getByTestId("preview-stops")).toHaveText(
      "Останавливается, как только кто-то подтвердит, отложит или закроет группу алертов, или цепочка остановится или начнётся заново",
    );
    await expect(editor.getByTestId("rules-first-save")).toHaveText(
      "Ваши правила больше не будут следовать правилам организации. «Вернуть правила организации» вернёт их.",
    );
    // The gateway was connected again by the spec before, and the person has no contact at it yet.
    await expect(
      normal.getByRole("combobox", { name: "Действие 1", exact: true }).locator("option"),
    ).toHaveText([
      "Упоминание в треде",
      "Звонок через шлюз оповещений — Сначала подтвердите контакт для звонков/SMS ниже.",
      "Ожидание",
    ]);
    await expect(actionAt(normal, 0).getByRole("button")).toHaveText([
      "Выше",
      "Ниже",
      "Убрать",
      "Добавить действие",
    ]);
    await normal.getByRole("button", { name: "Добавить действие", exact: true }).click();
    await normal.getByRole("combobox", { name: "Действие 2", exact: true }).selectOption("wait");
    for (const [minutes, word] of [
      [1, "минута"],
      [3, "минуты"],
      [5, "минут"],
    ] as const) {
      await setMinutes(normal, 1, minutes);
      await expect(actionAt(normal, 1).locator("span[aria-hidden='true']")).toHaveText(word);
    }
    await expect(actionAt(normal, 1).getByTestId("rule-action-warning")).toHaveText(
      "Ожидание в конце ничего не делает",
    );
    await setMinutes(normal, 1, 61);
    await expect(actionAt(normal, 1).getByTestId("rule-action-problems")).toHaveText(
      "Ожидание — от 1 до 60 минут.",
    );
    await shot(page, "rules-editor-ru");
    await editor.getByRole("button", { name: "Отмена" }).click();
    await expect(editor).toHaveCount(0);
  } finally {
    await page.getByLabel(/^(Language|Язык)$/).selectOption("en");
  }
});

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The editor of whole Notification rule sequences in the profile against `muster dev`: the Verification of its story
// (C-41.AC-1 to AC-5, AC-8, AC-9). A Responder with a confirmed contact at the demo "Example Gateway" builds the
// important rule Mention, wait 3 minutes, call, wait 10 minutes, call, reads its preview and saves it as custom; an
// important Page of an Escalation step then Mentions them at once and calls the fake gateway after 3 and 13 minutes of
// the development clock. The checks of the limits, the warnings and "Merge the waits", a refusal of the server at its
// pointer, two gateways with a contact at one, a call whose gateway was deleted, a call of the Organization's rules
// without a contact, a stale If-Match from another tab, rules equal to the Organization's, the leave confirmation, no
// gateway at all, and the texts in Russian. Then the same editor for an Admin (C-41.AC-3, AC-6, AC-10): on a User's
// page, saving the User's rules as custom with the Audit log entry, a gateway without the User's contact unavailable,
// and no way in for a Responder or a Viewer; on Organization → Alert handling, under the page's "Managed by" warning,
// the default rules saved through updateOrganization, followed at once, with a stale If-Match after a rename, and no way
// in for a Responder.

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
  chooseLanguage,
  confirmContact,
  createChain,
  dropAssignees,
  dropRouting,
  ensureGateway,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fbr,
  linkMattermost,
  linkTelegram,
  pageBlockedTelegram,
  openProfile,
  removeChains,
  removeConnection,
  seedRouting,
  shot,
  signIn,
  signInAdmin,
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
  // Without a Mention, a direct message or a call.
  await normal.getByRole("button", { name: "Remove: action 1", exact: true }).click();
  for (let i = 0; i < 8; i++) {
    await normal.getByRole("button", { name: "Remove: action 2", exact: true }).click();
  }
  await expect(normal.getByTestId("rule-action")).toHaveCount(1);
  await expect(normal.getByTestId("rule-problem")).toHaveText(
    "A rule needs a Mention, a direct message or a call.",
  );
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
      /^Личное сообщение(?: — .+)?$/,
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
    await chooseLanguage(page, "en");
  }
});

const SERGEY = "nre-sergey";
const IVAN = "nre-ivan";
const RESPONDER = "nre-resp";
const VIEWER = "nre-viewer";
const SERGEY_PHONE = "+10000000073";
const NO_PERMISSION = "You do not have permission to see this page.";

const STALE_SETTINGS = "Someone else changed these settings. Reload to see them.";

interface OrganizationRead {
  direct_messages: boolean;
  name: string;
  instance_labels: string[];
  managed_by: string | null;
  notification_rules: { normal: Rules["normal"]; important: Rules["important"] };
}

async function readOrganization(): Promise<OrganizationRead> {
  const admin = await adminApi();
  try {
    return await admin.call<OrganizationRead>("GET", "/api/v1/organization");
  } finally {
    await admin.dispose();
  }
}

/**
 * Writes fields of the Organization's settings at the version read, as the Terraform provider or a script does: the
 * rest goes back as read, the mark too unless the fields name it.
 */
async function putOrganization(patch: Record<string, unknown>): Promise<void> {
  const admin = await adminApi();
  try {
    const { body, etag } = await organizationUpdate(patch);
    await admin.call("PUT", "/api/v1/organization", body, { "If-Match": etag });
  } finally {
    await admin.dispose();
  }
}

/** A valid update of the Organization's settings at the version read: everything as read, the fields applied. */
async function organizationUpdate(
  patch: Record<string, unknown>,
): Promise<{ body: Record<string, unknown>; etag: string }> {
  const admin = await adminApi();
  try {
    const res = await admin.context.get("/api/v1/organization");
    const org: Record<string, unknown> & { outgoing_heartbeat?: { proxy?: object } } =
      await res.json();
    const { id: _id, etag: _etag, critical_is_urgent: _urgent, outgoing_heartbeat, ...rest } = org;
    const proxy: Record<string, unknown> = { ...outgoing_heartbeat?.proxy };
    delete proxy.password_status;
    return {
      body: { ...rest, ...patch, outgoing_heartbeat: { proxy } },
      etag: res.headers().etag ?? "",
    };
  } finally {
    await admin.dispose();
  }
}

/** Sets the Admin's language through the API, which the next page load applies. */
async function adminLanguage(language: "en" | "ru" | null): Promise<void> {
  const admin = await adminApi();
  try {
    const me = await admin.call<{ user: { name: string } }>("GET", "/api/v1/me");
    await admin.call("PUT", "/api/v1/me", { name: me.user.name, language });
  } finally {
    await admin.dispose();
  }
}

test("an Admin edits a User's sequences on their page, which the User reads as custom; a gateway without the User's contact is unavailable; a Responder and a Viewer cannot open the page and get 403", async ({
  page,
  browser,
}) => {
  test.setTimeout(180_000);
  let sergeyId = "";
  let ivanId = "";
  const admin = await adminApi();
  try {
    gatewayId = await ensureGateway(admin);
    await admin.setNotificationRules(DEFAULTS);
    sergeyId = await ensureLocalUser(admin, SERGEY, "responder");
    ivanId = await ensureLocalUser(admin, IVAN, "responder");
    await ensureLocalUser(admin, RESPONDER, "responder");
    await ensureLocalUser(admin, VIEWER, "viewer");
    await admin.setUserNotificationRules(sergeyId, { state: "organization" });
    await admin.setUserNotificationRules(ivanId, { state: "organization" });
  } finally {
    await admin.dispose();
  }
  if (!(await hasConfirmedContact(sergeyId, gatewayId))) {
    await confirmContact(SERGEY, gatewayId, SERGEY_PHONE);
  }

  // 1. sergey's page: his normal rule becomes a Mention, a wait of 10 minutes and a Mention.
  await signInAdmin(page);
  await page.goto(`/admin/users/${sergeyId}`);
  const card = page.getByTestId("user-notification-rules");
  await expect(card.getByTestId("rule-normal")).toHaveText(
    "Normal: a Mention in the Thread of the Root message.",
  );
  await card.getByRole("button", { name: "Edit sequences" }).click();
  const editor = card.getByTestId("notification-rules-editor");
  await expect(editor.getByTestId("rules-first-save")).toHaveText(
    `${SERGEY}'s rules will no longer follow the Organization's rules. 'Reset to the Organization's rules' brings that back.`,
  );
  const normal = ruleOf(editor, "normal");
  await expect(
    normal.getByRole("heading", { name: `What happens when ${SERGEY} is Paged normally` }),
  ).toBeVisible();
  await addAction(normal);
  await setKind(normal, 1, "wait");
  await setMinutes(normal, 1, 10);
  await addAction(normal);
  await expect(moments(normal)).toHaveText([
    "At once: a Mention in the Thread",
    "After 10 min: the Mention again",
  ]);
  await expect(editor).not.toContainText("Managed by");
  await selectsFit(page, editor);
  await shot(page, "rules-editor-user");
  await saveOf(editor).click();
  await expect(editor).toHaveCount(0);
  await expect(card.getByTestId("rules-custom")).toBeVisible();
  const checker = await adminApi();
  try {
    const read = await checker.call<Rules>("GET", `/api/v1/users/${sergeyId}/notification-rules`);
    expect({ s: read.state, n: read.normal.map((a) => a.kind) }).toEqual({
      s: "custom",
      n: ["mention", "wait", "mention"],
    });
    const audit = await checker.call<{
      items: { action: string; resource_id: string; diff: { pointer: string }[] }[];
    }>("GET", "/api/v1/audit-log?action=notification_rules.updated&limit=1");
    expect(audit.items[0]?.action).toBe("notification_rules.updated");
    expect(audit.items[0]?.resource_id).toBe(sergeyId);
    expect(audit.items[0]?.diff.map((d) => d.pointer)).toContain("/normal");
  } finally {
    await checker.dispose();
  }
  // sergey is not asked anything; his profile shows the rules as custom with Reset.
  const sergeyContext = await browser.newContext();
  try {
    const sergey = await sergeyContext.newPage();
    await signIn(sergey, SERGEY, TEAM_SPEC_PASSWORD);
    await openProfile(sergey);
    const own = sergey.getByTestId("notification-rules-section");
    await expect(own.getByTestId("rule-normal")).toHaveText(
      "Normal: a Mention in the Thread and again after 10 minutes if you did not answer.",
    );
    await expect(own.getByTestId("rules-custom")).toContainText(
      "These rules are custom: they were set by you, through the API or by an Admin.",
    );
    await expect(
      own.getByRole("button", { name: "Reset to the Organization's rules" }),
    ).toBeVisible();
  } finally {
    await sergeyContext.close();
  }

  // 2. ivan has no confirmed contact: the call names him on his page, and asks for the contact in his profile.
  await page.goto(`/admin/users/${ivanId}`);
  const ivanCard = page.getByTestId("user-notification-rules");
  await ivanCard.getByRole("button", { name: "Edit sequences" }).click();
  const ivanEditor = ivanCard.getByTestId("notification-rules-editor");
  const ivanCall = ruleOf(ivanEditor, "normal").locator("option[value=call]");
  await expect(ivanCall).toHaveText(
    `Call through a Notification gateway — ${IVAN} has no confirmed contact for calls and SMS.`,
  );
  await expect(ivanCall).toBeDisabled();
  await ivanEditor.getByRole("button", { name: "Cancel" }).click();
  const ivanContext = await browser.newContext();
  try {
    const ivan = await ivanContext.newPage();
    await signIn(ivan, IVAN, TEAM_SPEC_PASSWORD);
    await openProfile(ivan);
    const own = await openEditor(ivan);
    await expect(ruleOf(own, "normal").locator("option[value=call]")).toHaveText(
      "Call through a Notification gateway — Confirm your contact for calls and SMS below first.",
    );
  } finally {
    await ivanContext.close();
  }

  // 3. A Responder and a Viewer have no users:read: the page is not theirs, and the API refuses them.
  for (const login of [RESPONDER, VIEWER]) {
    const context = await browser.newContext();
    try {
      const other = await context.newPage();
      await signIn(other, login, TEAM_SPEC_PASSWORD);
      await other.goto(`/admin/users/${sergeyId}`);
      await expect(other.getByText(NO_PERMISSION)).toBeVisible();
      await expect(other.getByTestId("user-notification-rules")).toHaveCount(0);
    } finally {
      await context.close();
    }
    const { ctx, csrf } = await session(login);
    try {
      const path = `/api/v1/users/${sergeyId}/notification-rules`;
      expect((await ctx.get(path)).status()).toBe(403);
      const put = await ctx.put(path, {
        data: { state: "organization" },
        headers: { "X-CSRF-Token": csrf, "If-Match": '"1"' },
      });
      expect(put.status()).toBe(403);
    } finally {
      await ctx.dispose();
    }
  }

  // In Russian.
  await adminLanguage("ru");
  try {
    await page.goto(`/admin/users/${ivanId}`);
    const ruCard = page.getByTestId("user-notification-rules");
    await ruCard.getByRole("button", { name: "Редактировать цепочки" }).click();
    const ruEditor = ruCard.getByTestId("notification-rules-editor");
    await expect(ruEditor.getByTestId("rules-first-save")).toHaveText(
      `Правила пользователя ${IVAN} больше не будут следовать правилам организации. «Вернуть правила организации» вернёт их.`,
    );
    await expect(
      ruleOf(ruEditor, "important").getByRole("heading", {
        name: `Что произойдёт, когда пользователя ${IVAN} вызовут важно`,
      }),
    ).toBeVisible();
    await expect(ruleOf(ruEditor, "normal").locator("option[value=call]")).toHaveText(
      `Звонок через шлюз оповещений — У пользователя ${IVAN} нет подтверждённого контакта для звонков и SMS.`,
    );
    await shot(page, "rules-editor-user-ru");
  } finally {
    await adminLanguage("en");
  }
});

test("an Admin edits the Organization's default rules on Alert handling under the page's Managed by warning; the rules follow at once, the Audit log has the diff, a stale If-Match keeps the edits, and a Responder cannot open the page", async ({
  page,
  browser,
}) => {
  test.setTimeout(180_000);
  const admin = await adminApi();
  try {
    await ensureGateway(admin);
    await admin.setNotificationRules({
      normal: DEFAULTS.normal,
      important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 600 }, { kind: "mention" }],
    });
    await admin.setUserNotificationRules(olgaId, { state: "organization" });
  } finally {
    await admin.dispose();
  }
  const { name, instance_labels: labels } = await readOrganization();
  // The mark is set as the Terraform provider sets it.
  await putOrganization({ managed_by: "terraform" });
  try {
    await signInAdmin(page);
    await page.goto("/admin/organization/alert-handling");
    const warning = page.getByText(
      "This organization is managed by terraform. Changes you save here are undone by the next run of terraform: change its code instead.",
    );
    await expect(warning).toBeVisible();
    const card = page.getByTestId("default-notification-rules");
    await expect(card.getByTestId("default-rule-important")).toHaveText(
      "Important: a Mention in the Thread and again after 10 minutes if you did not answer.",
    );
    await card.getByRole("button", { name: "Edit sequences" }).click();
    const editor = card.getByTestId("notification-rules-editor");
    await expect(editor.getByTestId("rules-follow")).toHaveText(
      "Users who follow these rules follow a change at once.",
    );
    await expect(warning).toBeVisible();
    await expect(editor.getByText(/managed by/i)).toHaveCount(0);
    // The Organization has no contacts: a call is offered through the gateway.
    const normal = ruleOf(editor, "normal");
    await addAction(normal);
    await setKind(normal, 1, "call");
    await expect(moments(normal)).toHaveText([
      `At once: a Mention in the Thread and a call through ${GATEWAY_NAME}`,
    ]);
    await normal.getByRole("button", { name: "Remove: action 2", exact: true }).click();
    // Mention, wait 2, wait 3, Mention: two waits in a row merge into one of 5 minutes.
    const important = ruleOf(editor, "important");
    await expect(
      important.getByRole("heading", {
        name: "What happens when someone who follows these rules is Paged importantly",
      }),
    ).toBeVisible();
    await setMinutes(important, 1, 2);
    await important.getByRole("button", { name: "Add action after action 2", exact: true }).click();
    await setKind(important, 2, "wait");
    await setMinutes(important, 2, 3);
    await expect(actionAt(important, 2).getByTestId("rule-action-warning")).toHaveText(
      "Two waits in a row add upMerge the waits",
    );
    await actionAt(important, 2).getByRole("button", { name: "Merge the waits" }).click();
    await expect(actionAt(important, 1).getByRole("spinbutton")).toHaveValue("5");
    await expect(moments(important)).toHaveText([
      "At once: a Mention in the Thread",
      "After 5 min: the Mention again",
    ]);
    await selectsFit(page, editor);
    await shot(page, "rules-editor-organization");

    // Another tab renames the Organization first: the stale If-Match keeps the edits beside the rules as they are.
    await putOrganization({ name: `${name} renamed` });
    await saveOf(editor).click();
    await expect(editor.getByTestId("rules-stale")).toContainText(
      "The rules changed in the meantime. They are shown as they are now; try again.",
    );
    await expect(editor.getByTestId("rules-current-important")).toHaveText(
      "Important: a Mention in the Thread and again after 10 minutes if you did not answer.",
    );
    await expect(actionAt(important, 1).getByRole("spinbutton")).toHaveValue("5");
    await saveOf(editor).click();
    await expect(editor).toHaveCount(0);
    await expect(warning).toBeVisible();
    await expect(card.getByTestId("default-rule-important")).toHaveText(
      "Important: a Mention in the Thread and again after 5 minutes if you did not answer.",
    );
    // The form above, unchanged, takes up the version the rules saved instead of calling it someone else's: no
    // conflict, and an Instance label then saves without a 412.
    await expect(page.getByText(STALE_SETTINGS)).toHaveCount(0);
    await page.getByRole("button", { name: "Add label" }).click();
    await page
      .getByRole("textbox", { name: /^Instance labels, entry \d+$/ })
      .last()
      .fill("nre_zone");
    const labelsSaved = page.waitForResponse(
      (r) => r.url().endsWith("/api/v1/organization") && r.request().method() === "PUT",
      { timeout: 15_000 },
    );
    await page.getByRole("button", { name: "Save", exact: true }).first().click();
    expect((await labelsSaved).status()).toBe(200);
    await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
    await expect(page.getByText(STALE_SETTINGS)).toHaveCount(0);

    const org = await readOrganization();
    expect(org.instance_labels).toContain("nre_zone");
    expect(org.managed_by).toBe("terraform");
    expect(org.name).toBe(`${name} renamed`);
    expect(org.notification_rules.important.map((a) => a.wait_seconds ?? 0)).toEqual([0, 300, 0]);
    // A User who follows the Organization's rules reads the new rule at once.
    const olga = await myRules(OLGA);
    expect(olga.state).toBe("organization");
    expect(olga.important.map((a) => a.wait_seconds ?? 0)).toEqual([0, 300, 0]);
    // The Audit log has the change of the important rule with its before and after.
    const checker = await adminApi();
    try {
      const audit = await checker.call<{
        items: { action: string; diff: { pointer: string; before: unknown; after: unknown }[] }[];
      }>("GET", "/api/v1/audit-log?action=organization.updated&limit=5");
      // The newest entry is the Instance labels' save; the rules' is the one before it.
      const change = audit.items
        .flatMap((e) => e.diff)
        .find((d) => d.pointer === "/notification_rules/important");
      expect(audit.items.every((e) => e.action === "organization.updated")).toBe(true);
      expect(JSON.stringify(change?.before ?? null)).toContain('"wait_seconds":600');
      expect(JSON.stringify(change?.after ?? null)).toContain('"wait_seconds":300');
    } finally {
      await checker.dispose();
    }

    // A Responder has no organization:write: the page is not theirs, and the API refuses their update.
    const context = await browser.newContext();
    try {
      const petr = await context.newPage();
      await signIn(petr, PETR, TEAM_SPEC_PASSWORD);
      await petr.goto("/admin/organization/alert-handling");
      await expect(petr.getByText(NO_PERMISSION)).toBeVisible();
      await expect(petr.getByTestId("default-notification-rules")).toHaveCount(0);
    } finally {
      await context.close();
    }
    const { ctx, csrf } = await session(PETR);
    try {
      const { body, etag } = await organizationUpdate({ notification_rules: DEFAULTS });
      const put = await ctx.put("/api/v1/organization", {
        data: body,
        headers: { "X-CSRF-Token": csrf, "If-Match": etag },
      });
      expect(put.status(), await put.text()).toBe(403);
    } finally {
      await ctx.dispose();
    }

    // In Russian.
    await adminLanguage("ru");
    try {
      await page.goto("/admin/organization/alert-handling");
      const ruCard = page.getByTestId("default-notification-rules");
      await ruCard.getByRole("button", { name: "Редактировать цепочки" }).click();
      const ruEditor = ruCard.getByTestId("notification-rules-editor");
      await expect(ruEditor.getByTestId("rules-follow")).toHaveText(
        "Пользователи, которые следуют этим правилам, сразу получат изменение.",
      );
      await expect(
        ruleOf(ruEditor, "normal").getByRole("heading", {
          name: "Что произойдёт, когда того, кто следует этим правилам, вызовут обычно",
        }),
      ).toBeVisible();
      await expect(ruCard.getByTestId("default-rules-note")).toHaveCount(0);
      await shot(page, "rules-editor-organization-ru");
    } finally {
      await adminLanguage("en");
    }
  } finally {
    await putOrganization({ managed_by: null, name, instance_labels: labels });
    const restore = await adminApi();
    try {
      await restore.setNotificationRules(DEFAULTS);
    } finally {
      await restore.dispose();
    }
  }
});

for (const language of ["en", "ru"] as const) {
  test(`Direct messages at 360 px in ${language}: choice, preview, blocked Telegram and the Organization switch`, async ({
    page,
    browser,
  }) => {
    test.setTimeout(180_000);
    const ru = language === "ru";
    const key = "direct" + language;
    const login = key + "-ivan";
    const telegramId = ru ? 7642 : 7641;
    const admin = await adminApi();
    const initial = await readOrganization();
    const me = await admin.call<{ user: { language?: "en" | "ru" | null } }>("GET", "/api/v1/me");
    const context = await browser.newContext({ viewport: { width: 360, height: 820 } });
    try {
      if (!initial.direct_messages) await putOrganization({ direct_messages: true });
      await dropAssignees(key);
      const seed = await seedRouting(key);
      const userId = await ensureLocalUser(admin, login, "responder");
      const telegram = await linkTelegram(admin, login, telegramId);
      await page.setViewportSize({ width: 360, height: 820 });
      await signIn(page, login, TEAM_SPEC_PASSWORD);
      await page.goto("/profile");
      if (ru) await chooseLanguage(page, "ru");
      const section = page.getByTestId("notification-rules-section");
      const edit = section.getByRole("button", {
        name: ru ? "Редактировать цепочки" : "Edit sequences",
      });
      const editor = section.getByTestId("notification-rules-editor");
      const important = ruleOf(editor, "important");
      const normal = ruleOf(editor, "normal");
      const save = editor.getByRole("button", { name: ru ? "Сохранить" : "Save", exact: true });
      const cancel = editor.getByRole("button", { name: ru ? "Отмена" : "Cancel", exact: true });
      const kind = (rule: Locator, index: number) =>
        actionAt(rule, index).getByRole("combobox").first();
      const link = (rule: Locator, index: number) =>
        actionAt(rule, index).getByRole("combobox").nth(1);
      await edit.click();
      await expect(kind(important, 0).locator("option[value=direct_message]")).toHaveText(
        ru ? "Личное сообщение" : "Direct message",
      );
      await kind(important, 0).selectOption("direct_message");
      await setMinutes(important, 1, 3);
      await kind(important, 2).selectOption("direct_message");
      await expect(
        actionAt(important, 0).getByText(ru ? "в Telegram" : "in Telegram", { exact: true }),
      ).toBeVisible();
      await expect(moments(important)).toHaveText(
        ru
          ? ["Сразу: личное сообщение в Telegram", "Через 3 мин: снова личное сообщение"]
          : ["At once: a direct message in Telegram", "After 3 min: the direct message again"],
      );
      await selectsFit(page, editor);
      const sending = page.waitForRequest(
        (req) => req.method() === "PUT" && req.url().endsWith("/api/v1/me/notification-rules"),
      );
      await save.click();
      const sent: { important: unknown[] } = (await sending).postDataJSON();
      expect(sent.important).toEqual([
        { kind: "direct_message" },
        { kind: "wait", wait_seconds: 180 },
        { kind: "direct_message" },
      ]);
      await expect(section.getByTestId("rule-important")).toContainText(
        ru ? "личное сообщение в Telegram" : "a direct message in Telegram",
      );
      await expectNoHorizontalScroll(page);

      await linkMattermost(login, seed.connectionId, "ivan", "u-ivan");
      await page.reload();
      await edit.click();
      await expect(link(important, 0)).toHaveValue(telegram);
      for (const messenger of ["Telegram", "Mattermost"]) {
        await expect(
          link(important, 0).locator("option", { hasText: (ru ? "в " : "in ") + messenger }),
        ).toBeEnabled();
      }
      await selectsFit(page, editor);
      if (!ru) {
        // Change just the outgoing action, past the editor's checks, to exercise both real 422 pointers.
        for (const [id, message] of [
          [undefined, "Choose an Account link."],
          ["AK0000000000A1", "Link a Telegram, Mattermost or Slack account first"],
        ] as const) {
          await setMinutes(important, 1, 4);
          await page.route("**/api/v1/me/notification-rules", async (route) => {
            if (route.request().method() !== "PUT") return route.continue();
            const body: { important: unknown[] } = route.request().postDataJSON();
            body.important[0] = { kind: "direct_message", account_link_id: id };
            await route.continue({ postData: JSON.stringify(body) });
          });
          await save.click();
          await expect(actionAt(important, 0).getByTestId("rule-action-problems")).toHaveText(
            message,
          );
          await page.unrouteAll();
          if (id === undefined) {
            await expect(link(important, 0)).toHaveValue("");
            await expect(save).toBeDisabled();
            await link(important, 0).selectOption(telegram);
            await expect(save).toBeEnabled();
          }
          await setMinutes(important, 1, 3);
        }
      }
      await cancel.click();
      await pageBlockedTelegram(admin, seed, userId, telegramId);
      await page.reload();
      const warning = ru
        ? "Бот заблокирован: личные сообщения до вас не доходят"
        : "The bot is blocked: direct messages do not reach you";
      await expect(page.getByTestId("link-unreachable")).toHaveText(warning);
      await edit.click();
      await expect(link(important, 0)).toHaveValue(telegram);
      await expect(actionAt(important, 0).getByTestId("rule-action-unavailable")).toContainText(
        ru ? "Бот заблокирован в Telegram" : "The bot is blocked in Telegram",
      );
      await kind(normal, 0).selectOption("direct_message");
      await expect(link(normal, 0).locator("option", { hasText: "Telegram" })).toBeDisabled();
      await expect(moments(normal)).toContainText(
        ru ? "личное сообщение в Mattermost" : "a direct message in Mattermost",
      );
      await selectsFit(page, editor);

      const settings = await context.newPage();
      await adminLanguage(language);
      await signInAdmin(settings);
      await settings.goto(`/admin/users/${userId}`);
      await expect(settings.getByTestId("link-unreachable")).toHaveText(warning);
      await settings
        .getByTestId("user-notification-rules")
        .getByRole("button", { name: ru ? "Редактировать цепочки" : "Edit sequences" })
        .click();
      await expect(
        settings
          .getByTestId("editor-important")
          .getByTestId("rule-action")
          .first()
          .getByRole("combobox")
          .nth(1),
      ).toHaveValue(telegram);
      await expectNoHorizontalScroll(settings);
      await settings.goto("/admin/organization/alert-handling");
      const setDirectMessages = async (enabled: boolean) => {
        await settings
          .getByRole("switch", { name: ru ? "Личные сообщения" : "Direct messages", exact: true })
          .setChecked(enabled);
        await settings
          .getByRole("button", { name: ru ? "Сохранить" : "Save", exact: true })
          .click();
        await expect(settings.getByTestId("alert-handling-status")).toHaveText(
          ru ? "Сохранено." : "Saved.",
        );
      };
      await setDirectMessages(false);
      await expectNoHorizontalScroll(settings);
      const disabled = ru ? "Выключено администратором" : "Turned off by an Admin";
      await save.click();
      await expect(actionAt(normal, 0).getByTestId("rule-action-problems")).toHaveText(disabled);
      await cancel.click();
      const unavailable = ru
        ? "личное сообщение в Telegram — недоступно: выключено администратором"
        : "a direct message in Telegram — unavailable: turned off by an Admin";
      await expect(section.getByTestId("rule-important")).toContainText(unavailable);
      await edit.click();
      await expect(moments(important).first()).toContainText(unavailable);
      const option = kind(normal, 0).locator("option[value=direct_message]");
      await expect(option).toBeDisabled();
      await expect(option).toContainText(disabled);
      await expect(actionAt(important, 0).getByTestId("rule-action-unavailable")).toHaveText(
        ru ? "недоступно: выключено администратором" : "unavailable: turned off by an Admin",
      );
      await selectsFit(page, editor);
      await setMinutes(important, 1, 6);
      await save.click();
      await expect(editor).toHaveCount(0);
      expect((await myRules(login)).important[0]).toMatchObject({
        kind: "direct_message",
        account_link_id: telegram,
        unavailable_reason: "direct_messages_disabled",
      });

      // A hint to the still-open editor must replace the disabled states from the API in place.
      await edit.click();
      await setMinutes(important, 1, 7);
      await expect(link(important, 0)).toBeDisabled();
      await setDirectMessages(true);
      await expect(link(important, 0)).toBeEnabled();
      await expect(link(important, 0)).toHaveValue(telegram);
      await expect(option).toBeEnabled();
      await expect(moments(important).first()).toHaveText(
        ru ? "Сразу: личное сообщение в Telegram" : "At once: a direct message in Telegram",
      );
      await expect(actionAt(important, 1).getByRole("spinbutton")).toHaveValue("7");
      await cancel.click();
      await expect(section.getByTestId("rule-important")).not.toContainText(unavailable);

      // The saved words on both pages follow the switch without opening either editor.
      const userPage = await context.newPage();
      await userPage.goto(`/admin/users/${userId}`);
      const userRules = userPage
        .getByTestId("user-notification-rules")
        .getByTestId("rule-important");
      await expect(userRules).toContainText(
        ru ? "личное сообщение в Telegram" : "a direct message in Telegram",
      );
      const saved = [section.getByTestId("rule-important"), userRules];
      await setDirectMessages(false);
      for (const words of saved) await expect(words).toContainText(unavailable);
      await edit.click();
      await expect(moments(important).first()).toContainText(unavailable);
      await cancel.click();
      await expect(section.getByTestId("rule-important")).toContainText(unavailable);
      await setDirectMessages(true);
      for (const words of saved) {
        await expect(words).toContainText(
          ru ? "личное сообщение в Telegram" : "a direct message in Telegram",
        );
        await expect(words).not.toContainText(unavailable);
      }

      // A blocked link can outlive its rule. Neither editor is open during these changes.
      await edit.click();
      for (const index of [0, 2]) await kind(important, index).selectOption("mention");
      await save.click();
      await expect(editor).toHaveCount(0);
      await userPage.goto(`/admin/users/${userId}`);
      for (const words of saved) {
        await expect(words).toBeVisible();
        await expect(words).not.toContainText("Telegram");
      }
      const warnings = [page, userPage].map((p) => p.getByTestId("link-unreachable"));
      for (const status of warnings) await expect(status).toHaveText(warning);
      await setDirectMessages(false);
      for (const status of warnings) await expect(status).toHaveCount(0);
      await setDirectMessages(true);
      for (const status of warnings) await expect(status).toHaveText(warning);

      // The API accepts an unreachable link. Restore a saved action before removing its link.
      const restored = await putMyRules(login, {
        state: "custom",
        normal: DEFAULTS.normal,
        important: [{ kind: "direct_message", account_link_id: telegram }],
      });
      expect(restored.status).toBe(200);
      await userPage.goto(`/admin/users/${userId}`);
      await expect(userRules).toContainText("Telegram");
      // Removing the link must immediately update the rules beside it on the Admin's User page.
      await userPage
        .getByTestId("account-link-row")
        .filter({ hasText: "Telegram" })
        .getByRole("button", { name: ru ? /^Удалить / : /^Remove / })
        .click();
      await userPage
        .getByRole("dialog")
        .getByRole("button", { name: ru ? "Удалить" : "Remove", exact: true })
        .click();
      await expect(userRules).toContainText(
        ru ? "недоступно: привязка аккаунта удалена" : "unavailable: the account link was deleted",
      );
    } finally {
      await context.close();
      await putOrganization({ direct_messages: initial.direct_messages });
      await adminLanguage(me.user.language ?? null);
      await admin.dispose();
      await dropAssignees(key);
    }
  });
}

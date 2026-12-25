// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Helpers of the end-to-end specs and of the documentation screenshots: the API as the development Admin, the database
// of the run, the fake IdP, the fake bridge and the fake Slack and Telegram servers of `muster dev`, the realistic
// addresses its routes send to the fakes, the removal of what a spec created, TOTP codes and the layout checks.

import { createHmac } from "node:crypto";

import { expect, request, type APIRequestContext, type Locator, type Page } from "@playwright/test";
import { Client, type QueryResult } from "pg";

export const APP = "http://localhost:8080";
export const FAKE_IDP = "http://127.0.0.1:18090";
export const ADMIN_LOGIN = "admin@example.org";
/** The control API of the fake Alertmanager of `muster dev`. */
export const FAM = "http://127.0.0.1:19093/_fake";
/** The control APIs of the fake Telegram server and of the two fake Mattermost servers of `muster dev`. */
export const FTG = "http://127.0.0.1:18081/_fake";
export const FMM = "http://127.0.0.1:18065/_fake";
export const FMM2 = "http://127.0.0.1:18066/_fake";
/** The published token of the first Mattermost bot, the one of the demo Connection "Example Mattermost". */
export const MM_TOKEN = "muster-dev-mattermost-token";
/** The published tokens of the second bots of the fake servers, for which `muster dev` creates no Connection. */
export const MM_SECOND_TOKEN = "muster-dev-mattermost-token-b";
export const TG_SECOND_TOKEN = "234567:dev-telegram-token-b";
/** The fake bridge of `muster dev` and its control API. */
export const BRIDGE_URL = "http://127.0.0.1:18094";
export const FBR = `${BRIDGE_URL}/_fake`;
/** The published token of the fake bridge's first bot, the one of the demo Connection "Example Bridge". */
export const BRIDGE_TOKEN = "muster-dev-bridge-token";
/** The published token of the fake bridge's second bot, for which `muster dev` creates no Connection. */
export const BRIDGE_SECOND_TOKEN = "muster-dev-bridge-token-b";
/** The fake Slack server of `muster dev` and its control API. */
export const SLACK_URL = "http://127.0.0.1:18097";
export const FSL = `${SLACK_URL}/_fake`;
/** The published tokens of the fake Slack server's second app, b, for which `muster dev` creates no Connection. */
export const SLACK_SECOND_BOT_TOKEN = "xoxb-muster-dev-slack-token-b";
export const SLACK_SECOND_APP_TOKEN = "xapp-muster-dev-slack-token-b";
/**
 * The realistic addresses that `muster dev` routes to its fake servers for their published tokens (internal/devmode):
 * the default Bot API base URL, a Mattermost server and a bridge, which the documentation screenshots show instead of a
 * fake server's loopback address.
 */
export const TELEGRAM_BOT_API = "https://api.telegram.org";
export const CHAT_URL = "https://chat.example.org";
export const BRIDGE_EXAMPLE_URL = "https://bridge.example.org";
/** The ingestion endpoint that the fake Alertmanager's receivers send to. */
export const INGEST_URL = "http://localhost:8081/api/v1/ingest";
const CLOCK = "http://localhost:8082/_dev/clock";
// The published development password of `muster dev`.
export const ADMIN_PASSWORD = "muster-dev-password";

/**
 * How far the development clock runs ahead of the real time, in seconds. The specs of a run share one `muster dev`,
 * so a spec that compares a time it writes with the business clock adds this offset.
 */
export async function devClockOffset(): Promise<number> {
  const res = await fetch("http://localhost:8082/_dev/clock");
  expect(res.ok).toBe(true);
  const body = parse<{ offset_seconds: number }>(await res.text());
  return body.offset_seconds;
}

/** Moves the development clock forward; it moves the business clock of `muster dev`, never the real clock. */
export async function advance(seconds: number): Promise<void> {
  const res = await fetch(CLOCK, {
    method: "POST",
    body: JSON.stringify({ advance_seconds: seconds }),
  });
  expect(res.ok).toBe(true);
}

/** Calls the control API of the fake Alertmanager: groups, their Alerts, receivers and notifications. */
export async function fam(method: string, path: string, body?: unknown): Promise<void> {
  const res = await fetch(`${FAM}${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  expect(res.ok, `${method} ${path}: ${res.status} ${await res.text()}`).toBe(true);
}

/**
 * Sends a notification of a fake group with its options (reason, list, max_alerts, …) and waits until Muster processed
 * every Snapshot of the Integration it goes to.
 */
export async function notify(
  integrationId: string,
  group: string,
  options: Record<string, unknown>,
): Promise<void> {
  await fam("POST", `/groups/${group}/notify`, options);
  await processed(integrationId);
}

/** Waits until Muster processed every Snapshot of the Integration integrationId that it stored. */
export async function processed(integrationId: string): Promise<void> {
  const admin = await adminApi();
  try {
    await expect
      .poll(async () => {
        const page = await admin.call<{ items: unknown[] }>(
          "GET",
          `/api/v1/stored-snapshots?integration=${integrationId}&state=pending`,
        );
        return page.items.length;
      })
      .toBe(0);
  } finally {
    await admin.dispose();
  }
}

/**
 * Creates an Integration without Static labels, a token for it and a receiver of the fake Alertmanager with the same
 * name that sends to it. Returns the Integration's id.
 */
export async function fakeIntegration(name: string): Promise<string> {
  const admin = await adminApi();
  try {
    const integration = await admin.call<{ id: string }>("POST", "/api/v1/integrations", {
      name,
      connection_mode: "webhook_only",
      static_labels: {},
      duplicate_window_seconds: 45,
      heartbeat: { enabled: false },
    });
    const token = await admin.call<{ value: string }>(
      "POST",
      `/api/v1/integrations/${integration.id}/tokens`,
      { name: "fake" },
    );
    await fam("POST", "/receivers", { name, url: INGEST_URL, token: token.value });
    return integration.id;
  } finally {
    await admin.dispose();
  }
}

/**
 * Creates a Route with the profile (Paging by default) for the alerts whose label is value (the label "team" by
 * default), grouped by groupKey. Returns its id.
 */
export async function createRoute(
  name: string,
  value: string,
  groupKey: string[],
  profile = "paging",
  label = "team",
): Promise<string> {
  const admin = await adminApi();
  try {
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    const route = await admin.call<{ id: string }>("POST", "/api/v1/routes", {
      name,
      matchers: [{ label, op: "=", value }],
      group_key: groupKey,
      destination_ids: [],
      policy: profiles.items.find((p) => p.id === profile)?.policy,
    });
    return route.id;
  } finally {
    await admin.dispose();
  }
}

/**
 * Moves the open Alert Groups of a Route to the Default route and deletes the Route, so that the specs after this one
 * see only their own Routes.
 */
export async function deleteRoute(id: string): Promise<void> {
  const admin = await adminApi();
  try {
    await admin.call("POST", `/api/v1/routes/${id}/move-open-alert-groups`);
    await admin.call("DELETE", `/api/v1/routes/${id}`);
  } finally {
    await admin.dispose();
  }
}

/** Calls the control API of the fake bridge and returns its answer, null for none. */
export async function fbr<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${FBR}${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  expect(res.ok, `${method} ${path}: ${res.status} ${text}`).toBe(true);
  return parse<T>(text === "" ? "null" : text);
}

/** The capabilities of the fake bridge by default: no group mentions and no mentions of everyone in the chat. */
export const DEFAULT_BRIDGE_CAPABILITIES = {
  buttons: {
    max_per_message: 10,
    max_per_row: 5,
    data_max_bytes: 64,
    styles: ["primary", "danger", "neutral", "success"],
  },
  thread_messages: "all",
  direct_messages: { bot_can_start: true },
  private_answers: ["ephemeral", "popup"],
  native_mentions: true,
  quiet_messages: true,
  status_color: true,
  delete: { max_age_seconds: null },
  deletion_events: true,
} as const;

/**
 * Puts back what the specs change in the fake bridge's configuration, which both of its bots share: protocol version
 * 1, user lookup by login, no link template, edits that never expire, both event delivery modes and nobody the bots
 * cannot write to.
 */
export async function resetFakeBridge(): Promise<void> {
  await fbr("PUT", "/config", {
    protocol_version: "1",
    capabilities: DEFAULT_BRIDGE_CAPABILITIES,
    user_lookup: "login",
    link_url_template: null,
    limits: { max_body_length: 4000, edit_max_age_seconds: null },
    event_delivery: ["poll", "push"],
    revoked: [],
    dm_blocked: [],
  });
}

/** The demo Notification gateway of `muster dev`: the fake bridge's gateway bot, polling under the fake's /gateway. */
export const GATEWAY_NAME = "Example Gateway";
export const GATEWAY_TOKEN = "muster-dev-gateway-token";
export const GATEWAY_URL = `${BRIDGE_URL}/gateway`;

/** The id of the demo gateway, which is created again and checked when a spec removed it. */
export async function ensureGateway(admin: Api): Promise<string> {
  const list = await admin.call<{ items: NamedConnection[] }>(
    "GET",
    "/api/v1/connections?limit=500",
  );
  const found = list.items.find((c) => c.name === GATEWAY_NAME);
  if (found !== undefined) {
    return found.id;
  }
  const created = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
    type: "bridge",
    name: GATEWAY_NAME,
    base_url: GATEWAY_URL,
    bot_token: GATEWAY_TOKEN,
    event_delivery: "poll",
    proxy: { enabled: false },
    limiter: { limit: 10, per_seconds: 1 },
  });
  await checkConnection(admin, created.id);
  return created.id;
}

/** The six-digit code the fake gateway last received for the contact, once it has. */
export async function sentCode(contact: string): Promise<string> {
  let code = "";
  await expect
    .poll(async () => {
      const sent = await fbr<{ contact: string; text: string }[]>("GET", "/notifications");
      const last = sent.filter((n) => n.contact === contact).at(-1);
      code = /\b(\d{6})\b/.exec(last?.text ?? "")?.[1] ?? "";
      return code;
    })
    .not.toBe("");
  return code;
}

/** Adds the contact of the local user login at the gateway gatewayId and confirms it with the code the fake received. */
export async function confirmContact(
  login: string,
  gatewayId: string,
  contact: string,
): Promise<string> {
  const api = await Api.signIn(login, TEAM_SPEC_PASSWORD);
  try {
    const added = await api.call<{ id: string }>("POST", "/api/v1/me/gateway-contacts", {
      connection_id: gatewayId,
      contact,
    });
    const code = await sentCode(contact);
    await api.call("POST", `/api/v1/me/gateway-contacts/${added.id}/confirmation`, { code });
    return added.id;
  } finally {
    await api.dispose();
  }
}

/** Calls the control API of the fake Slack server and returns its answer, null for none. */
export async function fsl<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${FSL}${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  expect(res.ok, `${method} ${path}: ${res.status} ${text}`).toBe(true);
  return parse<T>(text === "" ? "null" : text);
}

/** The scopes of the fake Slack server's bot tokens by default, which lack usergroups:read. */
export const SLACK_DEFAULT_SCOPES =
  "chat:write,im:write,channels:read,groups:read,users:read,users:read.email";

/**
 * Puts back what the specs change in the configuration of the fake Slack server's second app: its default scopes and
 * channels — "alerts" with the bot, "other" without —, no other program connected to it, no request_url.
 */
export async function resetFakeSlack(): Promise<void> {
  await fsl("PUT", "/config", {
    scopes: { b: null },
    channels: { b: null },
    extra_connections: { b: null },
    request_url: { b: null },
    revoked: [],
  });
}

/**
 * Creates the Slack Connection name to the fake Slack server's second app, in Socket Mode, and checks it, so that Muster
 * knows its bot, workspace and app. Returns its id.
 */
export async function createSlackConnection(admin: Api, name = "ui"): Promise<string> {
  const created = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
    type: "slack",
    name,
    event_mode: "socket",
    bot_token: SLACK_SECOND_BOT_TOKEN,
    app_token: SLACK_SECOND_APP_TOKEN,
    proxy: { enabled: false },
    limiter: { limit: 50, per_seconds: 60 },
  });
  await checkConnection(admin, created.id);
  return created.id;
}

interface NamedConnection {
  id: string;
  name: string;
}

/** The id of the Connection name; it fails when there is none. */
export async function connectionNamed(admin: Api, name: string): Promise<string> {
  const page = await admin.call<{ items: NamedConnection[] }>(
    "GET",
    "/api/v1/connections?limit=500",
  );
  const found = page.items.find((c) => c.name === name);
  expect(found, `the Connection ${name}`).toBeDefined();
  return found?.id ?? "";
}

/** Runs the check of a Connection, which stores the info a bridge answers, and expects it to pass. */
export async function checkConnection(admin: Api, id: string): Promise<void> {
  const result = await admin.call<{ ok: boolean }>("POST", `/api/v1/connections/${id}/checks`);
  expect(result.ok, `the check of ${id}`).toBe(true);
}

/**
 * Creates the Bridge Connection name to the fake bridge's second bot, polling, and checks it, so that Muster has read
 * its info. Returns its id.
 */
export async function createBridgeConnection(admin: Api, name = "br"): Promise<string> {
  const created = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
    type: "bridge",
    name,
    base_url: BRIDGE_URL,
    bot_token: BRIDGE_SECOND_TOKEN,
    event_delivery: "poll",
    proxy: { enabled: false },
    limiter: { limit: 10, per_seconds: 1 },
  });
  await checkConnection(admin, created.id);
  return created.id;
}

/** Deletes every Connection named name, after the Destinations that use it, whatever an earlier run left. */
export async function removeBridgeConnection(admin: Api, name = "br"): Promise<void> {
  await removeConnectionNamed(admin, name);
}

/** Deletes every Slack Connection named name, after the Destinations that use it, whatever an earlier run left. */
export async function removeSlackConnection(admin: Api, name = "ui"): Promise<void> {
  await removeConnectionNamed(admin, name);
}

/** Calls the control API of the fake Mattermost server and returns its answer, null for none. */
export async function fmm<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${FMM}${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  expect(res.ok, `${method} ${path}: ${res.status} ${text}`).toBe(true);
  return parse<T>(text === "" ? "null" : text);
}

/** Edits of one Mattermost post, or every post when checking a test send. */
export async function postEdits(id?: string): Promise<number> {
  const requests = await fmm<{ method: string; path: string }[]>("GET", "/requests");
  return requests.filter(
    (r) =>
      r.method === "PUT" &&
      (id === undefined
        ? r.path.startsWith("/api/v4/posts/")
        : r.path === `/api/v4/posts/${id}/patch`),
  ).length;
}

/** Calls the control API of the fake Telegram server and returns its answer, null for none. */
export async function ftg<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${FTG}${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  expect(res.ok, `${method} ${path}: ${res.status} ${text}`).toBe(true);
  return parse<T>(text === "" ? "null" : text);
}

/** Deletes every Integration named name, whatever an earlier run left. */
export async function removeIntegration(admin: Api, name: string): Promise<void> {
  const page = await admin.call<{ items: NamedConnection[] }>(
    "GET",
    "/api/v1/integrations?limit=500",
  );
  for (const i of page.items.filter((x) => x.name === name)) {
    await admin.call("DELETE", `/api/v1/integrations/${i.id}`);
  }
}

/**
 * Deletes every item named name of the collection path, such as /api/v1/destinations, whatever an earlier run left;
 * query is added to the read of the list, such as ?limit=50.
 */
export async function removeNamed(
  admin: Api,
  path: string,
  name: string,
  query = "",
): Promise<void> {
  const page = await admin.call<{ items: NamedConnection[] }>("GET", `${path}${query}`);
  for (const item of page.items.filter((x) => x.name === name)) {
    await admin.call("DELETE", `${path}/${item.id}`);
  }
}

/** Deletes every Route named name, after moving its open Alert Groups to the Default route, as deleteRoute does. */
export async function removeRoute(admin: Api, name: string): Promise<void> {
  const page = await admin.call<{ items: NamedConnection[] }>("GET", "/api/v1/routes");
  for (const r of page.items.filter((x) => x.name === name)) {
    await admin.call("POST", `/api/v1/routes/${r.id}/move-open-alert-groups`);
    await admin.call("DELETE", `/api/v1/routes/${r.id}`);
  }
}

/** Deletes the Account links of the signed-in user of admin in one messenger, such as telegram. */
export async function removeAccountLinks(admin: Api, messenger: string): Promise<void> {
  const page = await admin.call<{ items: { id: string; messenger: string }[] }>(
    "GET",
    "/api/v1/me/account-links",
  );
  for (const l of page.items.filter((x) => x.messenger === messenger)) {
    await admin.call("DELETE", `/api/v1/me/account-links/${l.id}`);
  }
}

/** Deletes every Connection named name, after the Destinations that use it, whatever an earlier run left. */
export async function removeConnection(admin: Api, name: string): Promise<void> {
  await removeConnectionNamed(admin, name);
}

/** Deletes every Connection named name, after the Destinations that use it. */
async function removeConnectionNamed(admin: Api, name: string): Promise<void> {
  const connections = await admin.call<{ items: NamedConnection[] }>(
    "GET",
    "/api/v1/connections?limit=500",
  );
  const ids = connections.items.filter((c) => c.name === name).map((c) => c.id);
  if (ids.length === 0) {
    return;
  }
  const destinations = await admin.call<{ items: { id: string; connection_id?: string }[] }>(
    "GET",
    "/api/v1/destinations?limit=500",
  );
  for (const d of destinations.items) {
    if (d.connection_id !== undefined && ids.includes(d.connection_id)) {
      await admin.call("DELETE", `/api/v1/destinations/${d.id}`);
    }
  }
  for (const id of ids) {
    await admin.call("DELETE", `/api/v1/connections/${id}`);
  }
}

/** Runs SQL on the database of the run, which the global setup created. */
export async function sql(query: string, values: unknown[] = []): Promise<QueryResult> {
  return withClient((client) => client.query(query, values));
}

/** Only for setup that changes protected rows directly in this test database. */
export async function fixtureWrite(query: string, values: unknown[]): Promise<void> {
  await withClient(async (client) => {
    await client.query("BEGIN");
    try {
      await client.query("SET LOCAL muster.message_profile_writer = '2'");
      await client.query(query, values);
      await client.query("COMMIT");
    } catch (error) {
      await client.query("ROLLBACK");
      throw error;
    }
  });
}

async function withClient<T>(run: (client: Client) => Promise<T>): Promise<T> {
  const url = process.env.MUSTER_E2E_WEB_DATABASE_URL;
  if (url === undefined) {
    throw new Error(
      "MUSTER_E2E_WEB_DATABASE_URL is not set: run the specs through playwright.config.ts",
    );
  }
  const client = new Client({ connectionString: url });
  await client.connect();
  try {
    return await run(client);
  } finally {
    await client.end();
  }
}

/** Parses an answer of the API as the type the caller names; the specs check the values they use. */
// oxlint-disable-next-line typescript/no-unnecessary-type-parameters -- the caller names the type of the body
function parse<T>(text: string): T {
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the spec describes the body; the assertions check it
  return JSON.parse(text) as T;
}

/** The first column of the first row of a query. */
export async function scalar(query: string, values: unknown[] = []): Promise<unknown> {
  const result = await sql(query, values);
  const row: unknown = result.rows[0];
  return row !== null && typeof row === "object" ? Object.values(row)[0] : undefined;
}

/** An API client signed in as a local user, sending the CSRF token of its session. */
export class Api {
  readonly context: APIRequestContext;
  private readonly csrf: string;

  private constructor(context: APIRequestContext, csrf: string) {
    this.context = context;
    this.csrf = csrf;
  }

  static async signIn(login: string, password: string): Promise<Api> {
    const context = await request.newContext({ baseURL: APP });
    const res = await context.post("/api/v1/sessions", { data: { login, password } });
    expect(res.status(), await res.text()).toBe(201);
    const session = parse<{ csrf_token: string }>(await res.text());
    return new Api(context, session.csrf_token);
  }

  async call<T = unknown>(
    method: string,
    path: string,
    data?: unknown,
    headers: Record<string, string> = {},
  ): Promise<T> {
    const res = await this.context.fetch(path, {
      method,
      data,
      headers: { "X-CSRF-Token": this.csrf, ...headers },
    });
    expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBe(true);
    const text = await res.text();
    return parse<T>(text === "" ? "null" : text);
  }

  /** Creates a local user and returns its id and the token of its password setup link. */
  async createUser(login: string, role = "responder"): Promise<{ id: string; token: string }> {
    const created = await this.call<{ user: { id: string }; password_setup_link: { url: string } }>(
      "POST",
      "/api/v1/users",
      { name: login, login, role },
    );
    const token = new URL(created.password_setup_link.url).hash.replace(/^#token=/, "");
    return { id: created.user.id, token };
  }

  /** Sets the Organization's "TOTP required" policy. */
  async setTotpPolicy(policy: "nobody" | "local_users" | "everyone"): Promise<void> {
    await this.patchOrganization({ totp_required: policy });
  }

  /** Sets the Organization's default Notification rules through the API, as the web UI has no editor for them. */
  async setNotificationRules(rules: { normal: unknown[]; important: unknown[] }): Promise<void> {
    await this.patchOrganization({ notification_rules: rules });
  }

  /** Sets a User's Notification rules through the API, at the version read; `{ state: "organization" }` resets them. */
  async setUserNotificationRules(userId: string, change: unknown): Promise<void> {
    const path = `/api/v1/users/${userId}/notification-rules`;
    const res = await this.context.get(path);
    await this.call("PUT", path, change, { "If-Match": res.headers().etag ?? "" });
  }

  async setDirectMessages(enabled: boolean): Promise<void> {
    await this.patchOrganization({ direct_messages: enabled });
  }

  /** Changes fields of the Organization: reads it, and writes it back with the fields, at the version read. */
  private async patchOrganization(patch: Record<string, unknown>): Promise<void> {
    const res = await this.context.get("/api/v1/organization");
    const org = parse<
      Record<string, unknown> & { outgoing_heartbeat: { proxy: Record<string, unknown> } }
    >(await res.text());
    const { id: _id, etag: _etag, outgoing_heartbeat: heartbeat, ...rest } = org;
    const { password_status: _password, ...proxy } = heartbeat.proxy;
    await this.call(
      "PUT",
      "/api/v1/organization",
      { ...rest, ...patch, outgoing_heartbeat: { proxy } },
      { "If-Match": res.headers().etag ?? "" },
    );
  }

  async dispose(): Promise<void> {
    await this.context.dispose();
  }
}

/** Scripts the person the fake IdP approves next. */
export async function nextIdpUser(sub: string, login: string, groups: string[]): Promise<void> {
  const res = await fetch(`${FAKE_IDP}/_fake/next-user`, {
    method: "POST",
    body: JSON.stringify({ sub, preferred_username: login, groups }),
  });
  expect(res.status).toBe(204);
}

/** Disables a person at the fake IdP: their refresh token answers invalid_grant from now on. */
export async function disableIdpUser(sub: string): Promise<void> {
  const res = await fetch(`${FAKE_IDP}/_fake/users/${encodeURIComponent(sub)}/disable`, {
    method: "POST",
  });
  expect(res.status).toBe(204);
}

function base32Decode(text: string): Buffer {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = 0;
  let value = 0;
  const out: number[] = [];
  for (const c of text.replace(/[\s=]/g, "").toUpperCase()) {
    const index = alphabet.indexOf(c);
    if (index < 0) {
      throw new Error(`not base32: ${c}`);
    }
    value = (value << 5) | index;
    bits += 5;
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff);
      bits -= 8;
    }
  }
  return Buffer.from(out);
}

/** The current RFC 6238 code (SHA-1, 30 s, 6 digits) of a base32 secret, as `oathtool --totp -b` prints it. */
export function totpCode(secret: string, at: number = Date.now()): string {
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 1000 / 30)));
  const mac = createHmac("sha1", base32Decode(secret)).update(counter).digest();
  const offset = mac[mac.length - 1]! & 0x0f;
  const binary = mac.readUInt32BE(offset) & 0x7fffffff;
  return String(binary % 1_000_000).padStart(6, "0");
}

/** The secret the enrolment shows, without the spaces that group it. */
export async function shownSecret(page: Page): Promise<string> {
  const text = await page.getByTestId("totp-secret").textContent();
  return (text ?? "").replace(/\s/g, "");
}

/**
 * A code for the step offset steps from now; Muster accepts one step either way and each step once, so successive
 * codes of one user take increasing offsets. Near the end of a step it waits for the next one (at most 3 s), so that
 * the server checks the code in the step it was made for.
 */
export async function freshCode(page: Page, secret: string, offset = 0): Promise<string> {
  const left = 30_000 - (Date.now() % 30_000);
  if (left < 3_000) {
    await page.waitForTimeout(left + 100);
  }
  return totpCode(secret, Date.now() + offset * 30_000);
}

/**
 * How far a measured box may pass a limit and still be within it. Boxes are fractional, and the browser's layout units
 * can put an edge that sits on a limit a tiny fraction of a pixel past it, such as a dialog 360.0000038 pixels wide.
 * Whole numbers, such as scrollWidth and clientWidth, need no tolerance.
 */
export const SUBPIXEL = 0.5;

/** The page scrolls vertically only: nothing is wider than the viewport. */
export async function expectNoHorizontalScroll(page: Page): Promise<void> {
  const widths = await page.evaluate(() => ({
    scroll: document.documentElement.scrollWidth,
    client: document.documentElement.clientWidth,
  }));
  expect(
    widths.scroll,
    `scrollWidth ${widths.scroll} > clientWidth ${widths.client}`,
  ).toBeLessThanOrEqual(widths.client);
}

/** Collects the Content Security Policy violations of a page, to assert that there are none. */
export function watchCsp(page: Page): string[] {
  const violations: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" && message.text().includes("Content Security Policy")) {
      violations.push(message.text());
    }
  });
  return violations;
}

/** What a page did once it deleted an entity. */
export interface Deletion {
  /** The requests to the entity's path that went out after its DELETE. */
  reads: string[];
  /** The console errors of the page, and a live hint of the deletion that never reached it. */
  errors: string[];
}

/**
 * Watches a page delete the entity at path, such as `/api/v1/connections/CN…`, whose live hint is {type, id}. The
 * answer to the DELETE is held back until the hint of the deletion has reached the page, so that the page is still
 * open when the hint invalidates the entity's query; every request to path after the DELETE and every console error
 * is recorded. A page reads an entity no more once its deletion starts, as a read would answer 404.
 */
export async function watchDeletion(
  page: Page,
  path: string,
  hint: { type: string; id: string },
): Promise<Deletion> {
  const deletion: Deletion = { reads: [], errors: [] };
  let deleted = false;
  page.on("request", (r) => {
    if (new URL(r.url()).pathname !== path) {
      return;
    }
    if (r.method() === "DELETE") {
      deleted = true;
    } else if (deleted) {
      deletion.reads.push(`${r.method()} ${path}`);
    }
  });
  page.on("console", (message) => {
    if (message.type() === "error") {
      deletion.errors.push(message.text());
    }
  });
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      if (route.request().method() !== "DELETE") {
        await route.fallback();
        return;
      }
      // A stream of its own, open before the DELETE reaches the server, hears the hint of the deletion that the
      // page's stream hears too.
      const listener = await page.evaluateHandle(
        ({ url, type, id }) =>
          new Promise<{ heard: Promise<boolean> }>((opened, failed) => {
            const source = new EventSource(url);
            const heard = new Promise<boolean>((resolve) => {
              const timer = setTimeout(() => {
                source.close();
                resolve(false);
              }, 10_000);
              source.addEventListener("hint", (event) => {
                const data: unknown =
                  typeof event.data === "string" ? JSON.parse(event.data) : null;
                if (
                  typeof data === "object" &&
                  data !== null &&
                  "type" in data &&
                  "id" in data &&
                  data.type === type &&
                  data.id === id
                ) {
                  clearTimeout(timer);
                  source.close();
                  resolve(true);
                }
              });
            });
            source.addEventListener("open", () => opened({ heard }), { once: true });
            source.addEventListener("error", () => failed(new Error("no live-updates stream")), {
              once: true,
            });
          }),
        { url: "/api/v1/live-updates", ...hint },
      );
      const response = await route.fetch();
      if (!(await listener.evaluate((l) => l.heard))) {
        deletion.errors.push(`no live hint ${hint.type} ${hint.id} within 10 s`);
      }
      await listener.dispose();
      await route.fulfill({ response });
    },
  );
  return deletion;
}

/** Signs in through the local form. */
export async function signInLocally(page: Page, login: string, password: string): Promise<void> {
  await page.getByLabel("Login").fill(login);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
}

/** The refusal of the sign-in form while sign-in throttling holds a login back. */
const TOO_MANY_ATTEMPTS = /^Too many attempts\. Try again in (\d+) seconds?\.$/;

/**
 * Signs a local user in through the form and waits for the shell. A spec that refuses sign-ins may leave the source
 * address throttled; a success resets it, so a refused attempt is made again once the wait the page names has passed.
 */
export async function signIn(page: Page, login: string, password: string): Promise<void> {
  await page.goto("/sign-in");
  const tooMany = page.getByText(TOO_MANY_ATTEMPTS);
  const menu = page.getByTestId("user-menu-name");
  for (let attempt = 0; attempt < 5; attempt++) {
    await signInLocally(page, login, password);
    await expect(menu.or(tooMany)).toBeVisible();
    if (await menu.isVisible()) {
      return;
    }
    const seconds = Number(TOO_MANY_ATTEMPTS.exec((await tooMany.textContent()) ?? "")?.[1] ?? "1");
    await page.waitForTimeout(seconds * 1000 + 200);
  }
  await expect(menu).toBeVisible();
}

/** Signs in as the development Admin through the local form, retrying after sign-in throttling. */
export async function signInAdmin(page: Page): Promise<void> {
  await signIn(page, ADMIN_LOGIN, ADMIN_PASSWORD);
  await expect(page.getByTestId("user-menu-name")).toHaveText("admin");
}

/**
 * The API as the development Admin. A spec that refuses sign-ins may leave the source address throttled for a moment,
 * so a refused sign-in is tried again shortly.
 */
export async function adminApi(): Promise<Api> {
  for (let attempt = 0; attempt < 10; attempt++) {
    try {
      return await Api.signIn(ADMIN_LOGIN, ADMIN_PASSWORD);
    } catch {
      await new Promise((done) => setTimeout(done, 1500));
    }
  }
  return Api.signIn(ADMIN_LOGIN, ADMIN_PASSWORD);
}

/** Opens the Profile from the user menu, the only way to it besides its address; name is its text in the language shown. */
export async function openProfile(page: Page, name = "Profile"): Promise<void> {
  await page.getByTestId("user-menu-name").click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}

/**
 * Chooses a language on the open Profile and waits until it is saved, when the Profile says "Saved." in that language.
 * A page left or closed before then may cancel the save, and the user keeps the language they had.
 */
export async function chooseLanguage(page: Page, language: "en" | "ru"): Promise<void> {
  await page.getByLabel(/^(Language|Язык)$/).selectOption(language);
  await expect(page.getByTestId("preferences-status")).toHaveText(
    language === "ru" ? "Сохранено." : "Saved.",
  );
}

/** Saves a screenshot for the pull request next to the other test output. */
export async function shot(page: Page, name: string): Promise<void> {
  const dir = process.env.MUSTER_E2E_SCREENSHOTS;
  if (dir !== undefined && dir !== "") {
    await page.screenshot({ path: `${dir}/${name}.png`, fullPage: true });
  }
}

/** Saves a screenshot of one part of a page, such as a section of a form, as shot saves the page. */
export async function shotOf(locator: Locator, name: string): Promise<void> {
  const dir = process.env.MUSTER_E2E_SCREENSHOTS;
  if (dir !== undefined && dir !== "") {
    await locator.screenshot({ path: `${dir}/${name}.png` });
  }
}

/** The password of the local users the Team specs create. */
export const TEAM_SPEC_PASSWORD = "teams-password-1";

/** Creates a local user with a password unless the login exists, and returns its id. */
export async function ensureLocalUser(admin: Api, login: string, role: string): Promise<string> {
  const directory = await admin.call<{ items: { id: string; login?: string }[] }>(
    "GET",
    `/api/v1/user-directory?q=${encodeURIComponent(login)}`,
  );
  const found = directory.items.find((u) => u.login === login);
  if (found !== undefined) {
    return found.id;
  }
  const { id, token } = await admin.createUser(login, role);
  await admin.call("POST", "/api/v1/password-setups", { token, password: TEAM_SPEC_PASSWORD });
  return id;
}

/**
 * Creates the Team whose name and slug are slug with the people and the Team matchers, and returns its id. A Team that
 * exists is deleted first, so that a rerun starts from the same Team and not from what an earlier run left in it.
 */
export async function ensureTeam(
  admin: Api,
  slug: string,
  userIds: string[] = [],
  matchers: { label: string; op: string; value: string }[] = [],
): Promise<string> {
  await removeTeamsBySlug(admin, [slug]);
  const team = await admin.call<{ id: string }>("POST", "/api/v1/teams", {
    name: slug,
    slug,
    own_working_hours: false,
    matchers,
  });
  for (const id of userIds) {
    await admin.call("POST", `/api/v1/teams/${team.id}/users`, { user_id: id });
  }
  return team.id;
}

/** Deletes the Teams with these slugs, whatever an earlier run left. */
export async function removeTeamsBySlug(admin: Api, slugs: string[]): Promise<void> {
  const list = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  for (const team of list.items.filter((t) => slugs.includes(t.slug))) {
    await admin.call("DELETE", `/api/v1/teams/${team.id}`);
  }
}

/** The Team of bob. */
export const TEAM_BOB = "teams-bob";

/** The slugs of the two Teams a spec seeds with the prefix of its Alert names, so that no spec meets another's Teams. */
export function teamSlugs(prefix: string): { pay: string; sea: string } {
  const key = prefix.toLowerCase();
  return { pay: `payments-${key}`, sea: `search-${key}` };
}

/**
 * Seeds the Teams "payments-<prefix>" (with bob in it) and "search-<prefix>" (see teamSlugs), an Integration called
 * name and, through the fake Alertmanager, one Alert Group each for their slugs, team="checkout" and team="Payments"
 * as values of the Team label, and one of namespace="billing" without the Team label. The Alert names start with
 * prefix and end with a token of this call, so that a spec finds its own Alert Groups and a rerun on the same database
 * makes new ones instead of reopening those of the run before. Returns the Integration's id and name(kind), the Alert
 * name of "Payments", "Search", "Checkout", "Capital" or "Billing".
 */
export async function seedTeamAlerts(
  name: string,
  prefix: string,
): Promise<{ integrationId: string; name: (kind: string) => string }> {
  const run = Math.random().toString(36).slice(2, 7);
  const alertName = (kind: string) => `${prefix}${kind}${run}`;
  const slugs = teamSlugs(prefix);
  const admin = await adminApi();
  try {
    const bob = await ensureLocalUser(admin, TEAM_BOB, "responder");
    await ensureTeam(admin, slugs.pay, [bob]);
    await ensureTeam(admin, slugs.sea);
  } finally {
    await admin.dispose();
  }
  const integrationId = await fakeIntegration(name);
  const group = `${prefix}-teams`;
  await fam("PUT", `/groups/${group}`, {
    receiver: name,
    route: "{}",
    labels: { job: prefix },
  });
  const alerts: [string, Record<string, string>][] = [
    ["pay", { alertname: alertName("Payments"), team: slugs.pay }],
    ["sea", { alertname: alertName("Search"), team: slugs.sea }],
    ["che", { alertname: alertName("Checkout"), team: "checkout" }],
    ["cap", { alertname: alertName("Capital"), team: "Payments" }],
    ["bil", { alertname: alertName("Billing"), namespace: "billing" }],
  ];
  for (const [id, labels] of alerts) {
    await fam("PUT", `/groups/${group}/alerts/${id}`, {
      labels: { severity: "warning", job: prefix, ...labels },
      annotations: { summary: `${labels.alertname ?? ""} is firing` },
    });
  }
  await notify(integrationId, group, { reason: "first notification" });
  return { integrationId, name: alertName };
}

/** The id of the Alert Group of the Alert called alertname in the Integration, once Muster has made it. */
export async function alertGroupOf(integrationId: string, alertname: string): Promise<string> {
  const admin = await adminApi();
  try {
    let id = "";
    await expect
      .poll(async () => {
        const page = await admin.call<{ items: { alert_group?: { id: string } }[] }>(
          "GET",
          `/api/v1/integrations/${integrationId}/alerts?label=${encodeURIComponent(`alertname="${alertname}"`)}`,
        );
        id = page.items[0]?.alert_group?.id ?? "";
        return id;
      })
      .not.toBe("");
    return id;
  } finally {
    await admin.dispose();
  }
}

/** Replaces the Team matchers of the Team with this slug, as the Team page saves them. */
export async function setTeamMatchers(
  admin: Api,
  slug: string,
  matchers: { label: string; op: string; value: string }[],
): Promise<void> {
  const list = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  const id = list.items.find((t) => t.slug === slug)?.id;
  expect(id, `the Team ${slug}`).toBeDefined();
  const team = await admin.call<{ name: string; description: string; etag: string }>(
    "GET",
    `/api/v1/teams/${id}`,
  );
  await admin.call(
    "PUT",
    `/api/v1/teams/${id}`,
    { name: team.name, slug, description: team.description, own_working_hours: false, matchers },
    { "If-Match": team.etag },
  );
}

/** The five Destinations of routing to Teams, with the channels the fake Mattermost server has for them. */
export const ROUTING_DESTINATIONS = {
  "infra-critical": "ch-infra-critical",
  "infra-notice": "ch-infra-notice",
  "payments-critical": "ch-payments-critical",
  "payments-notice": "ch-payments-notice",
  "search-notice": "ch-search-notice",
} as const;

export type RoutingDestination = keyof typeof ROUTING_DESTINATIONS;

const ROUTING_BASES: RoutingDestination[] = [
  "infra-critical",
  "infra-notice",
  "payments-critical",
  "payments-notice",
  "search-notice",
];

/** A Destination entry of a Route or a Team. */
export interface RoutingEntry {
  destination_id: string;
  severity_condition?: "any" | "critical" | "below_critical";
}

/** One Alert of the fake Alertmanager for the Routes of routing to Teams. */
export interface RoutingAlert {
  /** The Alert's name, unique to the call: Alert Groups are looked up by it. */
  alertname: string;
  team: string;
  severity: "warning" | "critical";
  /** The key of the fake Alert; an Alert sent under the same key again is the same Alert. */
  id?: string;
  /** How many minutes ago the Alert started firing; the order of startsAt is the order of the rise of an Alert Group. */
  startedMinutesAgo?: number;
}

/** What a spec of routing to Teams works with, all of it named by its prefix so that no spec meets another's. */
export interface RoutingSeed {
  prefix: string;
  integrationId: string;
  connectionId: string;
  /** The value of the label `category` that only this run's Route takes, so that no earlier run's Alerts are previewed. */
  category: string;
  /** The Teams "payments-<prefix>" and "search-<prefix>" and the slug of a label value that names no Team. */
  slugs: { pay: string; sea: string; ops: string };
  /** The Destination, named "<base>-<prefix>". */
  destination: (base: RoutingDestination) => { id: string; name: string };
  /** The name of an Alert that is unique to this call. */
  alertName: (kind: string) => string;
  /** Sends the Alerts through the fake Alertmanager and waits until Muster processed them. */
  fire: (alerts: RoutingAlert[]) => Promise<void>;
}

/** The Route for the category of a seed, with its Destinations, option and Group key. */
export async function createRoutingRoute(
  seed: RoutingSeed,
  name: string,
  options: {
    entries: RoutingEntry[];
    deliverToTeams: boolean;
    groupKey?: string[];
  },
): Promise<string> {
  const admin = await adminApi();
  try {
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    const route = await admin.call<{ id: string }>("POST", "/api/v1/routes", {
      name,
      matchers: [{ label: "category", op: "=", value: seed.category }],
      group_key: options.groupKey ?? ["alertname", "system", "team"],
      destination_entries: options.entries,
      deliver_to_teams: options.deliverToTeams,
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
    return route.id;
  } finally {
    await admin.dispose();
  }
}

/** Sets the Destinations of the Team with the slug, replacing them as a whole. */
export async function setTeamDestinations(
  admin: Api,
  slug: string,
  entries: RoutingEntry[],
): Promise<void> {
  const list = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  const id = list.items.find((t) => t.slug === slug)?.id;
  expect(id, `the Team ${slug}`).toBeDefined();
  const team = await admin.call<{ name: string; description: string; etag: string }>(
    "GET",
    `/api/v1/teams/${id}`,
  );
  await admin.call(
    "PUT",
    `/api/v1/teams/${id}`,
    {
      name: team.name,
      slug,
      description: team.description,
      own_working_hours: false,
      destination_entries: entries,
    },
    { "If-Match": team.etag },
  );
}

/**
 * Seeds routing to Teams for a spec: a Mattermost Connection, the five Destinations "<base>-<prefix>", the Teams
 * "payments-<prefix>" and "search-<prefix>" and an Integration "<prefix>-routing" with its fake receiver. What an
 * earlier run of the same prefix left is removed first, so that a rerun starts from the same state.
 */
export async function seedRouting(prefix: string): Promise<RoutingSeed> {
  const key = prefix.toLowerCase();
  await dropRouting(key);
  const run = Math.random().toString(36).slice(2, 7);
  const slugs = { pay: `payments-${key}`, sea: `search-${key}`, ops: `devops-${key}` };
  const admin = await adminApi();
  const ids = new Map<RoutingDestination, string>();
  let connectionId = "";
  try {
    const connection = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
      type: "mattermost",
      name: `mm-${key}`,
      server_url: "http://127.0.0.1:18065",
      bot_token: "mm-dev-token",
      proxy: { enabled: false },
      limiter: { limit: 50, per_seconds: 1 },
    });
    connectionId = connection.id;
    const nobody = { everyone: "none", user_ids: [], groups: [] };
    const mentions = Object.fromEntries(
      [
        "new_alert_group",
        "new_alerts",
        "reopen",
        "ack_timeout",
        "snooze_ended",
        "rise_to_urgent",
      ].map((k) => [k, nobody]),
    );
    for (const base of ROUTING_BASES) {
      const channel = ROUTING_DESTINATIONS[base];
      const created = await admin.call<{ destination: { id: string } }>(
        "POST",
        "/api/v1/destinations",
        {
          type: "mattermost",
          name: `${base}-${key}`,
          connection_id: connectionId,
          team_id: "team-dev",
          channel_id: channel,
          mentions,
          limiter: { limit: 50, per_seconds: 1 },
        },
      );
      ids.set(base, created.destination.id);
    }
    await ensureTeam(admin, slugs.pay);
    await ensureTeam(admin, slugs.sea);
  } finally {
    await admin.dispose();
  }
  const name = `${key}-routing`;
  const integrationId = await fakeIntegration(name);
  const group = `${key}-routing`;
  await fam("PUT", `/groups/${group}`, { receiver: name, route: "{}", labels: { job: key } });
  const category = `infra-${key}-${run}`;
  return {
    prefix: key,
    integrationId,
    connectionId,
    category,
    slugs,
    destination: (base) => ({ id: ids.get(base) ?? "", name: `${base}-${key}` }),
    alertName: (kind) => `${kind}${run}`,
    fire: async (alerts) => {
      for (const alert of alerts) {
        const labels = {
          alertname: alert.alertname,
          category,
          team: alert.team,
          system: "k8s",
          severity: alert.severity,
        };
        await fam("PUT", `/groups/${group}/alerts/${alert.id ?? alert.alertname}`, {
          labels,
          annotations: { summary: `${alert.alertname} is firing` },
          ...(alert.startedMinutesAgo === undefined
            ? {}
            : { starts_at: new Date(Date.now() - alert.startedMinutesAgo * 60_000).toISOString() }),
        });
      }
      await notify(integrationId, group, { reason: "first notification" });
    },
  };
}

/** Removes what seedRouting created for the prefix, in the order the references allow; it is safe to call twice. */
export async function dropRouting(prefix: string): Promise<void> {
  const key = prefix.toLowerCase();
  const admin = await adminApi();
  try {
    const routes = await admin.call<{
      items: { id: string; name: string; matchers: { value: string }[] }[];
    }>("GET", "/api/v1/routes");
    for (const r of routes.items.filter((x) =>
      x.matchers.some((m) => m.value.startsWith(`infra-${key}-`)),
    )) {
      await admin.call("POST", `/api/v1/routes/${r.id}/move-open-alert-groups`);
      await admin.call("DELETE", `/api/v1/routes/${r.id}`);
    }
    await removeTeamsBySlug(admin, [`payments-${key}`, `search-${key}`, `devops-${key}`]);
    for (const base of ROUTING_BASES) {
      await removeNamed(admin, "/api/v1/destinations", `${base}-${key}`, "?limit=500");
    }
    await removeNamed(admin, "/api/v1/connections", `mm-${key}`, "?limit=500");
    await removeIntegration(admin, `${key}-routing`);
  } finally {
    await admin.dispose();
  }
}

/** The Teams of scenario 5 of C-27 that the "On call now" specs read, with the people and the Schedules in them. */
export const ON_CALL = {
  ivan: "ivan",
  petr: "petr",
  oleg: "oleg",
  zone: "Europe/Berlin",
} as const;

/** The slugs of the Teams, and the name of the Connection, of a set-up whose names start with prefix. */
export function onCallNames(prefix = ""): {
  devops: string;
  payments: string;
  search: string;
  connection: string;
  destination: string;
} {
  return {
    devops: `${prefix}devops`,
    payments: `${prefix}payments`,
    search: `${prefix}search`,
    connection: `${prefix}oncall-mm`,
    destination: `${prefix}payments-notice`,
  };
}

const ON_CALL_WEEKDAYS = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];

/** The weekday, the day and the hour of an instant on the wall clock of Berlin. */
function berlinWall(at: Date): { day: string; hour: number; weekday: string } {
  const p = Object.fromEntries(
    new Intl.DateTimeFormat("en-GB", {
      timeZone: ON_CALL.zone,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      hourCycle: "h23",
      weekday: "short",
    })
      .formatToParts(at)
      .map((x) => [x.type, x.value]),
  );
  return { day: `${p.year}-${p.month}-${p.day}`, hour: Number(p.hour), weekday: String(p.weekday) };
}

/** "Mon 10:00": the weekday and the time of an instant in Berlin, as "until …" reads. */
export function berlinStamp(iso: string): string {
  const at = new Date(iso);
  const weekday = new Intl.DateTimeFormat("en-US", {
    timeZone: ON_CALL.zone,
    weekday: "short",
  }).format(at);
  const clock = new Intl.DateTimeFormat("en-GB", {
    timeZone: ON_CALL.zone,
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(at);
  return `${weekday} ${clock}`;
}

/** The Monday at 10:00 in Berlin that the business clock's now has passed: where a weekly rotation starts. */
async function onCallRotationStart(): Promise<string> {
  const now = new Date(Date.now() + (await devClockOffset()) * 1000);
  const w = berlinWall(now);
  let back = ON_CALL_WEEKDAYS.indexOf(w.weekday);
  if (back === 0 && w.hour < 10) {
    back = 7;
  }
  const [y = 1970, m = 1, d = 1] = w.day.split("-").map(Number);
  return new Date(Date.UTC(y, m - 1, d - back)).toISOString().slice(0, 10);
}

/** Deletes what seedOnCall made: the Schedules and Teams, the Destination and Connection, whatever a run left. */
export async function removeOnCall(admin: Api, prefix = ""): Promise<void> {
  const names = onCallNames(prefix);
  const teams = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  const slugs: string[] = [names.devops, names.payments, names.search];
  for (const team of teams.items.filter((t) => slugs.includes(t.slug))) {
    const schedules = await admin.call<{ items: { id: string }[] }>(
      "GET",
      `/api/v1/schedules?team=${team.id}`,
    );
    for (const s of schedules.items) {
      await admin.call("DELETE", `/api/v1/schedules/${s.id}`);
    }
  }
  await removeTeamsBySlug(admin, slugs);
  await removeConnection(admin, names.connection);
}

/**
 * Sets up scenario 5 of C-27 and returns the ids: "devops" with the Admin and ivan, whose main Schedule has ivan
 * On-call until next Monday at 10:00; "payments" with petr, who has no Mattermost Account link, and the Mattermost
 * Destination "payments-notice", whose main Schedule has petr On-call now by an Override and nobody after it; and
 * "search", which has no Schedule and no one in it.
 */
export async function seedOnCall(
  admin: Api,
  prefix = "",
): Promise<{
  teams: { devops: string; payments: string; search: string };
  schedules: { devops: string; payments: string };
  users: { ivan: string; petr: string };
}> {
  const names = onCallNames(prefix);
  await removeOnCall(admin, prefix);
  const ivan = await ensureLocalUser(admin, ON_CALL.ivan, "responder");
  const petr = await ensureLocalUser(admin, ON_CALL.petr, "responder");
  const oleg = await ensureLocalUser(admin, ON_CALL.oleg, "responder");
  const me = await admin.call<{ user: { id: string } }>("GET", "/api/v1/sessions/current");
  const devops = await ensureTeam(admin, names.devops, [me.user.id, ivan, oleg]);
  const payments = await ensureTeam(admin, names.payments, [petr]);
  const search = await ensureTeam(admin, names.search);
  const connection = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
    type: "mattermost",
    name: names.connection,
    server_url: "http://127.0.0.1:18065",
    bot_token: "mm-dev-token",
    proxy: { enabled: false },
    limiter: { limit: 50, per_seconds: 1 },
  });
  const nobody = { everyone: "none", user_ids: [], groups: [] };
  const destination = await admin.call<{ destination: { id: string } }>(
    "POST",
    "/api/v1/destinations",
    {
      type: "mattermost",
      name: names.destination,
      connection_id: connection.id,
      team_id: "team-dev",
      channel_id: "ch-payments-notice",
      mentions: Object.fromEntries(
        [
          "new_alert_group",
          "new_alerts",
          "reopen",
          "ack_timeout",
          "snooze_ended",
          "rise_to_urgent",
        ].map((k) => [k, nobody]),
      ),
      limiter: { limit: 50, per_seconds: 1 },
    },
  );
  await setTeamDestinations(admin, names.payments, [
    { destination_id: destination.destination.id },
  ]);
  const start = await onCallRotationStart();
  const devopsMain = await admin.call<{ id: string }>("POST", "/api/v1/schedules", {
    team_id: devops,
    name: "Main",
    time_zone: ON_CALL.zone,
    rotation_layers: [
      {
        name: "Weekly",
        user_ids: [ivan, oleg],
        shift_length: "week",
        handover_time: "10:00",
        handover_day: "monday",
        start_date: start,
        limits: null,
      },
    ],
  });
  const paymentsMain = await admin.call<{ id: string }>("POST", "/api/v1/schedules", {
    team_id: payments,
    name: "Main",
    time_zone: ON_CALL.zone,
    // Both Rotation layers have a Shift of one minute a day, so that the Override is what makes petr On-call now and a
    // gap follows it, whatever the time of the run.
    rotation_layers: ["00:00", "12:00"].map((from, index) => ({
      name: index === 0 ? "Midnight" : "Noon",
      user_ids: [petr],
      shift_length: "week",
      handover_time: "10:00",
      handover_day: "monday",
      start_date: start,
      limits: {
        days: ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"],
        start: from,
        end: from === "00:00" ? "00:01" : "12:01",
      },
    })),
  });
  // petr is On-call now through an Override of three hours: a gap follows it.
  const now = Date.now() + (await devClockOffset()) * 1000;
  await admin.call("POST", `/api/v1/schedules/${paymentsMain.id}/overrides`, {
    user_id: petr,
    start: new Date(now - 60_000).toISOString(),
    end: new Date(now + 3 * 3600_000).toISOString(),
  });
  return {
    teams: { devops, payments, search },
    schedules: { devops: devopsMain.id, payments: paymentsMain.id },
    users: { ivan, petr },
  };
}

/** A Mention entry as the API takes it. */
export interface MentionEntryInput {
  target: Record<string, unknown>;
  events?: string[];
}

/** Replaces the Mention entries of a Destination, as the Destination page saves them: the rest goes as it was read. */
export async function setMentionEntries(
  admin: Api,
  destinationId: string,
  entries: MentionEntryInput[],
): Promise<void> {
  const read = await admin.call<Record<string, unknown> & { etag: string }>(
    "GET",
    `/api/v1/destinations/${destinationId}`,
  );
  const {
    id: _id,
    etag,
    mentions: _mentions,
    mention_entries: _entries,
    mention_warnings: _warnings,
    health: _health,
    routes: _routes,
    teams: _teams,
    created_at: _created,
    owning_team: _owner,
    team_name: _teamName,
    channel_name: _channelName,
    ...input
  } = read;
  await admin.call(
    "PUT",
    `/api/v1/destinations/${destinationId}`,
    { ...input, mention_entries: entries },
    { "If-Match": etag },
  );
}

/** Sets the Team mentions of the Team with this slug, replacing them as a whole. */
export async function setTeamMentions(
  admin: Api,
  slug: string,
  mentions: { connection_id: string; group: string; group_id?: string }[],
): Promise<void> {
  const list = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  const id = list.items.find((t) => t.slug === slug)?.id;
  expect(id, `the Team ${slug}`).toBeDefined();
  const team = await admin.call<{ name: string; description: string; etag: string }>(
    "GET",
    `/api/v1/teams/${id}`,
  );
  await admin.call(
    "PUT",
    `/api/v1/teams/${id}`,
    {
      name: team.name,
      slug,
      description: team.description,
      own_working_hours: false,
      team_mentions: mentions,
    },
    { "If-Match": team.etag },
  );
}

/** The names a seedMentions set-up starts with prefix. */
export function mentionNames(prefix: string): {
  route: string;
  integration: string;
  category: string;
} {
  return { route: `${prefix}route`, integration: `${prefix}int`, category: `${prefix}cat` };
}

/** Deletes what seedMentions made, the Route and the Integration first, then the Teams, Schedules and Connection. */
export async function removeMentions(admin: Api, prefix: string): Promise<void> {
  const names = mentionNames(prefix);
  await removeRoute(admin, names.route);
  await removeIntegration(admin, names.integration);
  await removeOnCall(admin, prefix);
}

/**
 * Sets up what the Mentions grid and the Timeline show, from scenario 4 of C-28: the Teams, Schedules and Connection of
 * seedOnCall (petr is On-call of "<prefix>payments" and has no Mattermost Account link), the Team mention
 * `payments_team` of "<prefix>payments" for its Connection, none for "<prefix>search", the Destination
 * "<prefix>payments-notice" with the entries "On-call of the Team from the label" and "Team from the label", and an
 * Alert Group of team="<prefix>payments" delivered there, whose Loud message could not mention petr.
 */
export async function seedMentions(prefix: string): Promise<{
  destinationId: string;
  connectionId: string;
  alertGroupId: string;
  teams: { devops: string; payments: string; search: string };
}> {
  const names = mentionNames(prefix);
  const on = onCallNames(prefix);
  const admin = await adminApi();
  try {
    await removeMentions(admin, prefix);
    const seeded = await seedOnCall(admin, prefix);
    const connectionId = await connectionNamed(admin, on.connection);
    await setTeamMentions(admin, on.payments, [
      { connection_id: connectionId, group: "payments_team" },
    ]);
    const destinations = await admin.call<{ items: { id: string; name: string }[] }>(
      "GET",
      "/api/v1/destinations?limit=500",
    );
    const destinationId = destinations.items.find((d) => d.name === on.destination)?.id ?? "";
    expect(destinationId, `the Destination ${on.destination}`).not.toBe("");
    await setMentionEntries(admin, destinationId, [
      { target: { kind: "on_call_of_teams_from_label" } },
      { target: { kind: "teams_from_label" } },
    ]);
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    const run = Math.random().toString(36).slice(2, 7);
    const category = `${names.category}-${run}`;
    await admin.call("POST", "/api/v1/routes", {
      name: names.route,
      matchers: [{ label: "category", op: "=", value: category }],
      group_key: ["alertname", "team"],
      destination_entries: [{ destination_id: destinationId }],
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
    const integrationId = await fakeIntegration(names.integration);
    await fam("PUT", `/groups/${names.integration}`, {
      receiver: names.integration,
      route: "{}",
      labels: { job: prefix },
    });
    const alertName = `${prefix}Queue${run}`;
    await fam("PUT", `/groups/${names.integration}/alerts/a`, {
      labels: { alertname: alertName, category, team: on.payments, severity: "warning" },
      annotations: { summary: `${alertName} is firing` },
    });
    await notify(integrationId, names.integration, { reason: "first notification" });
    const alertGroupId = await alertGroupOf(integrationId, alertName);
    // The Loud message is delivered by a worker: the warning of the Destination is what shows it was.
    await expect
      .poll(
        async () =>
          (
            await admin.call<{ mention_warnings: unknown[] }>(
              "GET",
              `/api/v1/destinations/${destinationId}`,
            )
          ).mention_warnings.length,
        { timeout: 30_000 },
      )
      .toBeGreaterThan(0);
    return { destinationId, connectionId, alertGroupId, teams: seeded.teams };
  } finally {
    await admin.dispose();
  }
}

/** The six Loud events of a Destination's Mentions, none of them mentioning anyone. */
export const NO_MENTIONS = Object.fromEntries(
  ["new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent"].map(
    (k) => [k, { everyone: "none", user_ids: [], groups: [] }],
  ),
);

/** Creates an Escalation chain with the steps, owned by the Team (none for the Organization), and returns its id. */
export async function createChain(
  admin: Api,
  name: string,
  owningTeamId: string | null,
  steps: unknown[],
): Promise<string> {
  const created = await admin.call<{ id: string }>("POST", "/api/v1/escalation-chains", {
    name,
    owning_team_id: owningTeamId,
    steps,
  });
  return created.id;
}

/** Replaces the Escalation chains of the Team with the slug, as the Team page saves them. */
export async function setTeamChains(
  admin: Api,
  slug: string,
  entries: { chain_id: string; severity_condition?: string }[],
): Promise<void> {
  const list = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  const id = list.items.find((t) => t.slug === slug)?.id;
  expect(id, `the Team ${slug}`).toBeDefined();
  const team = await admin.call<{ name: string; description: string; etag: string }>(
    "GET",
    `/api/v1/teams/${id}`,
  );
  await admin.call(
    "PUT",
    `/api/v1/teams/${id}`,
    {
      name: team.name,
      slug,
      description: team.description,
      own_working_hours: false,
      chain_entries: entries,
    },
    { "If-Match": team.etag },
  );
}

/**
 * Deletes the Escalation chains whose names start with prefix, whatever an earlier run left: the Teams that name one
 * stop naming it first. The Routes that name them must be deleted before.
 */
export async function removeChains(admin: Api, prefix: string): Promise<void> {
  const list = await admin.call<{
    items: {
      id: string;
      name: string;
      etag: string;
      referrers: { teams: { team: { slug: string } }[] };
    }[];
  }>("GET", "/api/v1/escalation-chains?limit=500");
  for (const chain of list.items.filter((c) => c.name.startsWith(prefix))) {
    for (const { team } of chain.referrers.teams) {
      await setTeamChains(admin, team.slug, []);
    }
    await admin.call("DELETE", `/api/v1/escalation-chains/${chain.id}`, undefined, {
      "If-Match": chain.etag,
    });
  }
}

/** Deletes the Schedules of the Teams with these slugs, so that the Teams can be deleted. */
export async function removeSchedulesOf(admin: Api, slugs: string[]): Promise<void> {
  const teams = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  for (const team of teams.items.filter((t) => slugs.includes(t.slug))) {
    const schedules = await admin.call<{ items: { id: string }[] }>(
      "GET",
      `/api/v1/schedules?team=${team.id}`,
    );
    for (const s of schedules.items) {
      await admin.call("DELETE", `/api/v1/schedules/${s.id}`);
    }
  }
}

/** Creates the Schedule "name" of the Team with the person on a weekly Rotation layer, and returns its id. */
export async function createSchedule(
  admin: Api,
  teamId: string,
  name: string,
  userId: string,
): Promise<string> {
  const start = new Date(Date.now() - 14 * 86_400_000).toISOString().slice(0, 10);
  const created = await admin.call<{ id: string }>("POST", "/api/v1/schedules", {
    team_id: teamId,
    name,
    time_zone: "UTC",
    rotation_layers: [
      {
        name: "Week",
        user_ids: [userId],
        shift_length: "week",
        handover_time: "10:00",
        handover_day: "monday",
        start_date: start,
        limits: null,
      },
    ],
  });
  return created.id;
}

/** What the specs of Assignees work with, all of it named by its key so that no spec meets another's. */
export interface AssigneeSeed {
  key: string;
  seed: RoutingSeed;
  /** The logins of the three people: ivan (devops) and petr (payments) are linked to Mattermost, olga is not. */
  logins: { ivan: string; petr: string; olga: string };
  /** The names of the Escalation chains and the slugs of their Teams. */
  chains: { devops: string; payments: string };
  teams: { devops: string; payments: string };
  alertname: string;
  groupId: string;
}

const LINK_CODE = /\b([2-9A-HJKMNP-Z]{8})\b/;

/** The direct messages the Mattermost bot of the fake server sent to a person, oldest first. */
async function mattermostDms(userId: string): Promise<string[]> {
  const all = await fmm<{ user_id: string; message: string }[]>("GET", "/dms");
  return all.filter((d) => d.user_id === userId).map((d) => d.message);
}

/** The code of the first direct message to the person after the before ones, polled until it arrives. */
async function newMattermostCode(userId: string, before: number): Promise<string> {
  let code = "";
  await expect
    .poll(async () => {
      const list = await mattermostDms(userId);
      code = list.length > before ? (LINK_CODE.exec(list.at(-1) ?? "")?.[1] ?? "") : "";
      return code;
    })
    .not.toBe("");
  return code;
}

/** Starts the demo Telegram bot in a private chat through the person's own web session and returns the Account link id. */
export async function linkTelegram(admin: Api, login: string, telegramId: number): Promise<string> {
  const owner = await Api.signIn(login, TEAM_SPEC_PASSWORD);
  try {
    const connection = await connectionNamed(admin, "Example Telegram");
    const start = await owner.call<{ deep_link: string }>(
      "POST",
      "/api/v1/me/account-links/telegram",
      { connection_id: connection },
    );
    const token = new URL(start.deep_link).searchParams.get("start");
    await ftg("POST", "/private", {
      token: "123456:dev-telegram-token",
      from: { id: telegramId, username: "ivan_t" },
      text: `/start ${token}`,
    });
    let id = "";
    await expect
      .poll(
        async () => {
          const links = await owner.call<{ items: { id: string; messenger: string }[] }>(
            "GET",
            "/api/v1/me/account-links",
          );
          id = links.items.find((link) => link.messenger === "telegram")?.id ?? "";
          return id;
        },
        { timeout: 30_000 },
      )
      .not.toBe("");
    return id;
  } finally {
    await owner.dispose();
  }
}

/** Page the User importantly through their stored rules with Telegram blocked. dropAssignees removes this seed. */
export async function pageBlockedTelegram(
  admin: Api,
  seed: RoutingSeed,
  userId: string,
  telegramId: number,
): Promise<string> {
  const chain = await createChain(admin, `${seed.prefix}-direct`, null, [
    { kind: "page_people", user_ids: [userId], importance: "important" },
    { kind: "wait", wait_seconds: 3600 },
  ]);
  const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  await admin.call("POST", "/api/v1/routes", {
    name: `${seed.prefix}-direct`,
    matchers: [{ label: "category", op: "=", value: seed.category }],
    group_key: ["alertname"],
    destination_entries: [
      { destination_id: seed.destination("infra-notice").id, severity_condition: "any" },
    ],
    chain_entries: [{ chain_id: chain, severity_condition: "any" }],
    deliver_to_teams: false,
    policy: profiles.items.find((profile) => profile.id === "paging")?.policy,
  });
  const alertname = seed.alertName("Blocked");
  await ftg("PUT", `/people/${telegramId}`, { blocked: true });
  try {
    await seed.fire([{ alertname, team: seed.slugs.pay, severity: "warning" }]);
    await expect
      .poll(
        async () => {
          const links = await admin.call<{
            items: { messenger: string; direct_messages: { reason: string | null } }[];
          }>("GET", `/api/v1/users/${userId}/account-links`);
          return links.items.find((link) => link.messenger === "telegram")?.direct_messages.reason;
        },
        { timeout: 60_000 },
      )
      .toBe("bot_blocked");
    return await alertGroupOf(seed.integrationId, alertname);
  } finally {
    await ftg("PUT", `/people/${telegramId}`, { started: true, blocked: false });
  }
}

/** Links the user with the login to the Mattermost user of the fake server through the Connection, as the person does in their profile. */
export async function linkMattermost(
  login: string,
  connectionId: string,
  username: string,
  userId: string,
): Promise<void> {
  const api = await Api.signIn(login, TEAM_SPEC_PASSWORD);
  try {
    // The fake server is shared by every spec and keeps the DMs of earlier seeds of the same fake user, so only a DM
    // that arrives after this request holds this request's code.
    const before = (await mattermostDms(userId)).length;
    const started = await api.call<{ request_id: string }>(
      "POST",
      "/api/v1/me/account-links/mattermost",
      { connection_id: connectionId, username },
    );
    const code = await newMattermostCode(userId, before);
    await api.call("POST", "/api/v1/me/account-links/mattermost/confirmation", {
      request_id: started.request_id,
      code,
    });
  } finally {
    await api.dispose();
  }
}

/**
 * Sets up scenario 2 of C-32 for a spec: the Route "Infrastructure" with the chain "devops" and the Team
 * "payments-<key>" with the chain "payments", both Paging through the Mattermost Destinations of routing to Teams, and
 * a firing warning Alert Group KubernetesContainerOOMKilled of payments. ivan (devops) is Paged by the first step of
 * devops, which waits two hours; petr (payments) and olga, who has no Mattermost Account link, by the first step of
 * payments, whose third step is only for critical and is skipped ten minutes on. Returns what the spec reads. What an
 * earlier run of the key left is removed first, and dropAssignees removes all of it.
 */
export async function seedAssignees(key: string): Promise<AssigneeSeed> {
  const k = key.toLowerCase();
  await dropAssignees(k);
  const seed = await seedRouting(k);
  const logins = { ivan: `${k}-ivan`, petr: `${k}-petr`, olga: `${k}-olga` };
  const chains = { devops: `${k}-devops`, payments: `${k}-payments` };
  const alertname = seed.alertName("KubernetesContainerOOMKilled");
  const admin = await adminApi();
  try {
    const ivan = await ensureLocalUser(admin, logins.ivan, "responder");
    const petr = await ensureLocalUser(admin, logins.petr, "responder");
    const olga = await ensureLocalUser(admin, logins.olga, "responder");
    const devopsTeam = await ensureTeam(admin, seed.slugs.ops, [ivan]);
    const paymentsTeam = await teamIdOf(admin, seed.slugs.pay);
    await admin.call("POST", `/api/v1/teams/${paymentsTeam}/users`, { user_id: petr });
    await setTeamDestinations(admin, seed.slugs.pay, [
      { destination_id: seed.destination("payments-critical").id, severity_condition: "critical" },
      {
        destination_id: seed.destination("payments-notice").id,
        severity_condition: "below_critical",
      },
    ]);
    await linkMattermost(logins.ivan, seed.connectionId, "ivan", "u-ivan");
    await linkMattermost(logins.petr, seed.connectionId, "petr", "u-petr");
    const devops = await createChain(admin, chains.devops, devopsTeam, [
      { kind: "page_people", user_ids: [ivan], importance: "normal" },
      { kind: "wait", wait_seconds: 7200 },
      { kind: "page_people", user_ids: [ivan], importance: "important" },
    ]);
    const payments = await createChain(admin, chains.payments, paymentsTeam, [
      { kind: "page_people", user_ids: [petr, olga], importance: "normal" },
      { kind: "wait", wait_seconds: 600 },
      {
        kind: "page_people",
        user_ids: [petr],
        importance: "important",
        severity_condition: "critical",
      },
      { kind: "wait", wait_seconds: 7200 },
    ]);
    await setTeamChains(admin, seed.slugs.pay, [{ chain_id: payments }]);
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name: `Infrastructure-${k}`,
      matchers: [{ label: "category", op: "=", value: seed.category }],
      group_key: ["alertname", "system"],
      deliver_to_teams: true,
      run_team_chains: true,
      destination_entries: [
        { destination_id: seed.destination("infra-critical").id, severity_condition: "critical" },
        {
          destination_id: seed.destination("infra-notice").id,
          severity_condition: "below_critical",
        },
      ],
      chain_entries: [{ chain_id: devops }],
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
  } finally {
    await admin.dispose();
  }
  await seed.fire([{ alertname, team: seed.slugs.pay, severity: "warning" }]);
  const groupId = await alertGroupOf(seed.integrationId, alertname);
  return {
    key: k,
    seed,
    logins,
    chains,
    teams: { devops: seed.slugs.ops, payments: seed.slugs.pay },
    alertname,
    groupId,
  };
}

/** Waits until the Alert Group has this many Assignees, 60 seconds at most: the Pages wait for the Root messages. */
export async function waitAssignees(groupId: string, count: number): Promise<void> {
  const admin = await adminApi();
  try {
    await expect
      .poll(
        async () => {
          const group = await admin.call<{ assignees: unknown[] }>(
            "GET",
            `/api/v1/alert-groups/${groupId}`,
          );
          return group.assignees.length;
        },
        { timeout: 60_000 },
      )
      .toBe(count);
  } finally {
    await admin.dispose();
  }
}

/** Removes what seedAssignees made, in the order the references allow; it is safe to call twice. */
export async function dropAssignees(key: string): Promise<void> {
  const k = key.toLowerCase();
  const admin = await adminApi();
  try {
    // The open Alert Groups of its Integration are resolved, so that no later spec lists them.
    const integrations = await admin.call<{ items: { id: string; name: string }[] }>(
      "GET",
      "/api/v1/integrations?limit=500",
    );
    for (const integration of integrations.items.filter((i) => i.name === `${k}-routing`)) {
      const groups = await admin.call<{ items: { id: string }[] }>(
        "GET",
        `/api/v1/alert-groups?integration=${integration.id}&status=firing&status=acknowledged&status=snoozed&limit=200`,
      );
      for (const g of groups.items) {
        await admin.call("POST", `/api/v1/alert-groups/${g.id}/resolve`, {});
      }
    }
    // The Routes that name the chains go first, then the chains, then the Teams that own them.
    const routes = await admin.call<{
      items: { id: string; matchers: { value: string }[] }[];
    }>("GET", "/api/v1/routes");
    for (const r of routes.items.filter((x) =>
      x.matchers.some((m) => m.value.startsWith(`infra-${k}-`)),
    )) {
      await admin.call("POST", `/api/v1/routes/${r.id}/move-open-alert-groups`);
      await admin.call("DELETE", `/api/v1/routes/${r.id}`);
    }
    await removeChains(admin, `${k}-`);
    // Deleting a User deletes their Account links, which the Connection of dropRouting needs gone.
    for (const login of [`${k}-ivan`, `${k}-petr`, `${k}-olga`, `${k}-anna`]) {
      const found = await admin.call<{ items: { id: string; login?: string }[] }>(
        "GET",
        `/api/v1/user-directory?q=${encodeURIComponent(login)}`,
      );
      for (const u of found.items.filter((x) => x.login === login)) {
        await admin.call("DELETE", `/api/v1/users/${u.id}`);
      }
    }
  } finally {
    await admin.dispose();
  }
  await dropRouting(k);
}

/** The id of the Team with the slug. */
export async function teamIdOf(admin: Api, slug: string): Promise<string> {
  const list = await admin.call<{ items: { id: string; slug: string }[] }>(
    "GET",
    "/api/v1/teams?limit=500",
  );
  const id = list.items.find((t) => t.slug === slug)?.id;
  expect(id, `the Team ${slug}`).toBeDefined();
  return id ?? "";
}

/**
 * The browser's clock and the Date header of the API's answers set to the business clock of `muster dev`, as all three
 * agree outside development mode: the SPA takes the server's now from that header, for "Start maintenance", and the
 * development clock moves the business clock alone. The stream of live updates is left as it is.
 */
export async function alignBrowserClock(page: Page): Promise<void> {
  const offset = (await devClockOffset()) * 1000;
  await page.clock.setSystemTime(Date.now() + offset);
  await page.route(
    (url) => url.pathname.startsWith("/api/v1/") && url.pathname !== "/api/v1/live-updates",
    async (route) => {
      const response = await route.fetch();
      const headers = response.headers();
      const date = Date.parse(headers.date ?? "");
      await route.fulfill({
        response,
        headers: Number.isNaN(date)
          ? headers
          : { ...headers, date: new Date(date + offset).toUTCString() },
      });
    },
  );
}

/**
 * Fires one Alert through the fake Alertmanager in a group of its own whose receiver sends to the Integration, and
 * waits until Muster processed it: an Alert Group of its labels.
 */
export async function fireAlert(
  integrationId: string,
  receiver: string,
  group: string,
  labels: Record<string, string>,
): Promise<void> {
  await fam("PUT", `/groups/${group}`, {
    receiver,
    route: "{}",
    labels: { alertname: labels.alertname ?? group },
  });
  await fam("PUT", `/groups/${group}/alerts/one`, {
    labels,
    annotations: { summary: `${labels.alertname ?? group} is firing` },
  });
  await notify(integrationId, group, { reason: "first notification" });
}

/** A Maintenance window as the specs read it through the API. */
export interface WindowRead {
  id: string;
  state: string;
  start: string;
  end: string;
  object: { type: string; id: string; name: string };
  kept_back_count: number;
}

/** The Maintenance windows of an object in a state, as the API lists them. */
export async function windowsOf(
  admin: Api,
  objectId: string,
  state: string,
): Promise<WindowRead[]> {
  const page = await admin.call<{ items: WindowRead[] }>(
    "GET",
    `/api/v1/maintenance-windows?object_id=${objectId}&state=${state}&limit=100`,
  );
  return page.items;
}

/** The calendar date of an instant in Europe/Berlin as YYYY-MM-DD. */
export function berlinDay(at: Date): string {
  return new Intl.DateTimeFormat("en-CA", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    timeZone: "Europe/Berlin",
  }).format(at);
}

/**
 * A time of a Maintenance window as its banner and section show it in Berlin, the time zone of the browser and of the
 * profiles of the specs: "14:30" today, "Sat, Dec 12, 02:00" this year, "Sat, Jan 2, 2027, 02:00" in another year.
 */
export function windowTimeText(iso: string, now: Date, language: "en" | "ru" = "en"): string {
  const zone = "Europe/Berlin";
  const at = new Date(iso);
  const day = berlinDay(at);
  const today = berlinDay(now);
  const time = { hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone: zone } as const;
  return new Intl.DateTimeFormat(
    language,
    day === today
      ? time
      : {
          weekday: "short",
          day: "numeric",
          month: "short",
          ...(day.slice(0, 4) === today.slice(0, 4) ? {} : { year: "numeric" }),
          ...time,
        },
  ).format(at);
}

/** An Alert Group that the specs of Attach and Detach make: its id, #N and title. */
export interface SeededGroup {
  id: string;
  number: number;
  title: string;
}

/** An Alert of the specs of Attach and Detach: its alertname, Route ("db" or "pay") and Severity level. */
export interface AttachAlert {
  name: string;
  route: "db" | "pay";
  severity: "warning" | "critical";
}

/** Deletes what seedAttach made under prefix, whatever an earlier run left: the Routes, the chain and the Integration. */
export async function dropAttach(prefix: string): Promise<void> {
  const admin = await adminApi();
  try {
    await removeRoute(admin, `${prefix}-databases`);
    await removeRoute(admin, `${prefix}-payments`);
    await removeChains(admin, `${prefix}-payments`);
    await removeIntegration(admin, prefix);
  } finally {
    await admin.dispose();
  }
}

/**
 * The setup of the specs of Attach and Detach (C-37), under prefix: the Integration prefix; the Route
 * "{prefix}-databases" for the Alerts of the category "{prefix}-db"; and the Route "{prefix}-payments" for those of
 * "{prefix}-pay", with the Escalation chain "{prefix}-payments", which waits an hour, so that it is still running when
 * its Alert Group is attached. Fires each Alert in a group of its own and returns its Alert Group by alertname, once
 * the chain of each one on payments runs.
 */
export async function seedAttach(
  prefix: string,
  alerts: readonly AttachAlert[],
): Promise<Record<string, SeededGroup>> {
  await dropAttach(prefix);
  const integrationId = await fakeIntegration(prefix);
  const admin = await adminApi();
  try {
    const chain = await createChain(admin, `${prefix}-payments`, null, [
      { kind: "wait", wait_seconds: 3600 },
    ]);
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    const policy = profiles.items.find((p) => p.id === "paging")?.policy;
    for (const [route, category, chains] of [
      ["databases", "db", []],
      ["payments", "pay", [{ chain_id: chain }]],
    ] as const) {
      await admin.call("POST", "/api/v1/routes", {
        name: `${prefix}-${route}`,
        matchers: [{ label: "category", op: "=", value: `${prefix}-${category}` }],
        group_key: ["alertname"],
        destination_ids: [],
        chain_entries: chains,
        policy,
      });
    }
    const groups: Record<string, SeededGroup> = {};
    for (const a of alerts) {
      await fireAlert(integrationId, prefix, a.name, {
        alertname: a.name,
        category: `${prefix}-${a.route}`,
        severity: a.severity,
      });
      const id = await alertGroupOf(integrationId, a.name);
      const read = await admin.call<{
        number: number;
        title: string;
        escalation_chains: { state: string }[];
      }>("GET", `/api/v1/alert-groups/${id}`);
      if (a.route === "pay") {
        await expect
          .poll(async () => {
            const now = await admin.call<{ escalation_chains: { state: string }[] }>(
              "GET",
              `/api/v1/alert-groups/${id}`,
            );
            return now.escalation_chains.map((c) => c.state);
          }, `the chain of ${a.name}`)
          .toEqual(["running"]);
      }
      groups[a.name] = { id, number: read.number, title: read.title };
    }
    return groups;
  } finally {
    await admin.dispose();
  }
}

/** Attaches the Alert Group to the main one through the API, as the Admin. */
export async function attachThroughApi(id: string, mainId: string): Promise<void> {
  const admin = await adminApi();
  try {
    await admin.call("POST", `/api/v1/alert-groups/${id}/attach`, { main_alert_group_id: mainId });
  } finally {
    await admin.dispose();
  }
}

/** Ends the active Maintenance windows of an object and deletes its planned ones, whatever an earlier run left. */
export async function clearWindows(admin: Api, objectId: string): Promise<void> {
  for (const w of await windowsOf(admin, objectId, "active")) {
    await admin.call("POST", `/api/v1/maintenance-windows/${w.id}/end`);
  }
  for (const w of await windowsOf(admin, objectId, "planned")) {
    await admin.call("DELETE", `/api/v1/maintenance-windows/${w.id}`);
  }
}

interface DirectPages {
  admin: Api;
  telegram: string;
  seed: RoutingSeed;
  userId: string;
  login: string;
  group: string;
  chain: string;
}

/** C-43 scenario 3. Read the outcomes of the actual Pages before opening views that load them once. */
export async function withDirectPages(
  page: Page,
  telegramId: number,
  messengers: "both" | "telegram",
  check: (data: DirectPages, ru: boolean) => Promise<void>,
): Promise<void> {
  const key = `direct${telegramId}`;
  const login = `${key}-anna`;
  const admin = await adminApi();
  let restoreDisabled = false;
  const cleanup = async () => {
    await removeSchedulesOf(admin, [`payments-${key}`]);
    await dropAssignees(key);
  };
  try {
    const org = await admin.call<{ direct_messages: boolean }>("GET", "/api/v1/organization");
    if (!org.direct_messages) {
      await admin.setDirectMessages(true);
      restoreDisabled = true;
    }
    await cleanup();
    const seed = await seedRouting(key);
    // Use a disposable Admin for both languages so that the bootstrap Admin's preferences stay intact.
    const userId = await ensureLocalUser(admin, login, "admin");
    const telegram = await linkTelegram(admin, login, telegramId);
    const important = [{ kind: "direct_message", account_link_id: telegram }];
    if (messengers === "both") {
      await linkMattermost(login, seed.connectionId, "dana", "u-dana");
      const links = await admin.call<{ items: { id: string; messenger: string }[] }>(
        "GET",
        `/api/v1/users/${userId}/account-links`,
      );
      const link = links.items.find((l) => l.messenger === "mattermost");
      if (!link) throw new Error("Missing Mattermost Account link");
      important.push({ kind: "direct_message", account_link_id: link.id });
    }
    const owner = await Api.signIn(login, TEAM_SPEC_PASSWORD);
    try {
      await owner.call("PUT", "/api/v1/me", { name: "Anna", language: "en" });
      await admin.setUserNotificationRules(userId, {
        state: "custom",
        normal: [{ kind: "mention" }],
        important,
      });
      const group = await pageBlockedTelegram(admin, seed, userId, telegramId);
      let chain = "";
      await expect
        .poll(
          async () => {
            const { items } = await admin.call<{
              items: {
                event: string;
                page_kind?: string;
                direct_connection?: { type: string };
                outcome?: string;
                reason?: string;
                chain?: { id: string };
              }[];
            }>("GET", `/api/v1/alert-groups/${group}/timeline?kind=escalation`);
            const pages = items.filter(
              (item) => item.event === "paged" && item.page_kind === "direct_message",
            );
            chain = pages[0]?.chain?.id ?? "";
            return pages
              .map((item) => [item.direct_connection?.type, item.outcome, item.reason ?? ""])
              .toSorted(([a], [b]) => (a ?? "").localeCompare(b ?? ""));
          },
          { timeout: 60_000 },
        )
        .toEqual([
          ...(messengers === "both" ? [["mattermost", "delivered", ""]] : []),
          ["telegram", "not_delivered", "bot_blocked"],
        ]);
      expect(chain).not.toBe("");
      const data = { admin, seed, userId, login, group, chain, telegram };
      await signIn(page, login, TEAM_SPEC_PASSWORD);
      await check(data, false);
      await owner.call("PUT", "/api/v1/me", { name: "Anna", language: "ru" });
      await check(data, true);
    } finally {
      await owner.dispose();
    }
  } finally {
    try {
      if (restoreDisabled) await admin.setDirectMessages(false);
      await ftg("PUT", `/people/${telegramId}`, { started: false, blocked: false });
      await cleanup();
    } finally {
      await admin.dispose();
    }
  }
}

/** Both entries of the refused Page and the delivered Page of the same step. */
export async function checkDirectTimeline(page: Page, group: string, ru: boolean): Promise<void> {
  await page.goto(`/alert-groups/${group}`);
  const texts = page.getByTestId("timeline-text");
  await expect(
    texts.filter({
      hasText: ru
        ? "Личное сообщение Anna в Telegram: не доставлено: бот заблокирован в Telegram"
        : "Direct message to Anna in Telegram: not delivered: the bot is blocked in Telegram",
    }),
  ).toHaveCount(2);
  await expect(
    texts.filter({
      hasText: ru
        ? "Личное сообщение Anna в Mattermost: доставлено"
        : "Direct message to Anna in Mattermost: delivered",
    }),
  ).toHaveCount(1);
}

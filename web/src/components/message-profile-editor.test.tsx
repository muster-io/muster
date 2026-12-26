// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider, onlineManager } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { useGetDestination } from "../api/gen/endpoints/destinations/destinations";
import {
  getGetMessageProfileQueryKey,
  getListMessageProfilesQueryKey,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { MessageProfile, Permission, Route } from "../api/gen/model";
import i18n from "../i18n";
import { applyHint } from "../lib/live";
import { testKey } from "../lib/message-test-session";
import { MessageLayoutPage } from "../routes/routes.$routeId_.message-layout";
import { alertGroup } from "../test/fixtures/alert-groups";
import { mattermostDestination } from "../test/fixtures/destinations";
import {
  alerts,
  commonLabels,
  defaults,
  detailed,
  groupLabels,
  operations,
  opsRoute,
  opsTarget,
  profilePreview,
} from "../test/fixtures/message-profiles";
import { checked, opened, published, tester } from "../test/fixtures/message-tests";
import { PETR, SERGEY, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- panel visibility and pointer interaction depend on CSS
import "../styles.css";
import { DestinationProfilePreview } from "./destination-profile-preview";
import { MessageProfileEditor } from "./message-profile-editor";

const catalogue = "/api/v1/message-profiles";
const profileUrl = catalogue + "/" + operations.id;
const routes = "/api/v1/routes";
const routeUrl = routes + "/" + opsRoute.id;
const preview = "/api/v1/message-profile-previews";
const targets = "/api/v1/destinations";
const send = targets + "/" + opsTarget.id + "/tests";
const read: Permission = "message-profiles:read";
const readers: Permission[] = [read, "routes:read"];
const editors: Permission[] = [...readers, "routes:write", "message-profiles:write"];
const testers: Permission[] = [
  ...editors,
  "templates:preview",
  "destinations:read",
  "destinations:test",
];
const save = () => page.getByTestId("profile-save");
const sendButton = () => page.getByTestId("profile-test");
const tree = () => page.getByRole("region", { name: "Structure" });
const calls: { method: string; path: string; body: unknown; match: string | null }[] = [];
const writes = () => calls.filter((call) => call.method !== "GET" && call.path !== preview);
const latest = () => calls.filter((call) => call.path === preview).at(-1)?.body;

beforeEach(async () => {
  await page.viewport(1280, 800);
  await i18n.changeLanguage("en");
  calls.length = 0;
});

afterEach(() => {
  onlineManager.setOnline(true);
  vi.restoreAllMocks();
});

function DestinationRead() {
  const query = useGetDestination(opsTarget.id, { query: { retry: false } });
  if (!query.data || query.data.type === "webhook") return null;
  return <DestinationProfilePreview destination={query.data} dirty readError={query.error} />;
}

interface Options {
  destination?: boolean | "live";
  route?: Route;
  profile?: MessageProfile;
  directId?: string;
  permissions?: Permission[];
  ready?: boolean | null;
  defaultId?: () => string;
  respond?: (path: string, method: string) => Response | Promise<Response> | undefined;
}

async function show({
  destination,
  route,
  profile = operations,
  directId,
  permissions = readers,
  ready = true,
  defaultId,
  respond,
}: Options) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(client, PETR, "admin", permissions);
  client.setQueryData(getGetMeQueryKey(), ready === null ? {} : { message_profiles_ready: ready });
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      location.origin,
    );
    const path = url.pathname;
    const method = init?.method ?? "GET";
    const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    calls.push({ method, path, body, match: new Headers(init?.headers).get("if-match") });
    const answer = respond?.(path, method);
    if (answer) return Promise.resolve(answer);
    if (path === catalogue)
      return Promise.resolve(
        reply(200, {
          ...defaults,
          default_message_profile_id: defaultId?.() ?? profile.id,
          items: [profile, detailed],
          next_cursor: null,
        }),
      );
    if (path === profileUrl && method === "GET") return Promise.resolve(reply(200, profile));
    if (path === routes) return Promise.resolve(reply(200, { items: [opsRoute] }));
    if (path === routeUrl && method === "GET") return Promise.resolve(reply(200, route));
    if (path === targets)
      return Promise.resolve(reply(200, { items: [opsTarget], next_cursor: null }));
    if (path === targets + "/" + opsTarget.id) return Promise.resolve(reply(200, opsTarget));
    if (path === preview) return Promise.resolve(reply(200, profilePreview()));
    if (path === send)
      return Promise.resolve(
        reply(200, {
          steps: [{ name: "message", duration_ms: 100, error_class: "none", response_status: 200 }],
          health: { state: "healthy" },
          request_log_run: "CR0000000000AA",
        }),
      );
    return Promise.resolve(reply(403, problem(403)));
  });
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => {
        if (destination === "live") return <DestinationRead />;
        if (destination && route) {
          const target = mattermostDestination({ routes: [{ id: route.id, name: route.name }] });
          return <DestinationProfilePreview destination={target} dirty />;
        }
        if (route && directId) return <MessageLayoutPage routeId={directId} profile />;
        return route ? (
          <MessageProfileEditor route={route} />
        ) : (
          <MessageProfileEditor profileId={directId ?? profile.id} />
        );
      },
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const view = await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { client, view };
}

async function move() {
  await tree().getByRole("button", { name: "Common Labels" }).click();
  await tree().getByRole("button", { name: "Move up" }).click();
  await expect.element(page.getByText("Unsaved changes")).toBeVisible();
}

const property = (name: string) =>
  page.getByTestId("block-properties").getByLabelText(name, { exact: true });

const alertsButton = () => tree().getByRole("button", { name: /^Alerts/ });
const inlineIssue = () => page.getByTestId("block-properties").getByRole("alert");

test("a channel edit without preview saves only the changed map and keeps the other differences", async () => {
  const { client } = await show({ route: opsRoute, permissions: editors });
  await page.getByLabelText("Settings layer").selectOptions("channel");
  await page.getByLabelText("Channel", { exact: true }).selectOptions("slack");
  await alertsButton().click();
  await property("Alert limit").fill("7");
  await property("Include resolved Alerts").selectOptions("no");
  await page.getByLabelText("Channel", { exact: true }).selectOptions("telegram");
  await expect.element(property("Alert limit")).toHaveValue(5);
  seedSession(client, PETR, "admin", readers);
  await expect.element(save()).not.toBeInTheDocument();
  await expect.element(property("Alert limit")).not.toBeInTheDocument();
  expect(writes()).toEqual([]);
  seedSession(client, PETR, "admin", editors);
  await page.getByLabelText("Channel", { exact: true }).selectOptions("slack");
  await expect.element(property("Alert limit")).toHaveValue(7);
  await save().click();
  await expect.poll(() => writes().length).toBe(1);
  expect(writes()[0]).toMatchObject({
    path: routeUrl,
    match: opsRoute.etag,
    method: "PUT",
  });
  const { name, matchers, group_key, policy } = opsRoute;
  expect(writes()[0]?.body).toEqual({
    name,
    matchers,
    group_key,
    policy,
    message_profile: {
      route_channels: {
        ...opsRoute.message_profile?.route_channels,
        slack: { changes: [{ id: alerts, settings: { limit: 7, show_resolved: false } }] },
      },
    },
  });
  expect(calls.some((call) => call.path === preview)).toBe(false);
});

for (const owner of ["profile", "route", "profile with preview Route"]) {
  test.each([
    { key: "order", thread: false, hidden: "none" },
    { key: "resolved_order", thread: false, hidden: "none" },
    { key: "order", thread: true, hidden: "none" },
    { key: "resolved_order", thread: true, hidden: "none" },
    { key: "order", thread: false, hidden: "block" },
    { key: "resolved_order", thread: false, hidden: "block" },
    { key: "resolved_order", thread: false, hidden: "block and resolved" },
    { key: "order", thread: true, hidden: "block" },
    { key: "resolved_order", thread: true, hidden: "block" },
    { key: "resolved_order", thread: true, hidden: "block and resolved" },
    { key: "order", thread: false, hidden: "selector" },
    { key: "resolved_order", thread: false, hidden: "selector" },
    { key: "order", thread: true, hidden: "selector" },
    { key: "resolved_order", thread: true, hidden: "selector" },
    { key: "resolved_order", thread: true, hidden: "all" },
  ])(
    owner + " review returns a missing $key label to Telegram (Thread $thread, hidden $hidden)",
    async ({ key, thread, hidden }) => {
      const profile = { ...operations, document: { blocks: operations.document.blocks } };
      const route =
        owner === "route"
          ? { ...opsRoute, message_profile: { profile_id: profile.id } }
          : undefined;
      const context = {
        ...opsRoute,
        message_profile: {
          profile_id: profile.id,
          route_override: { thread: { [key]: "identifier" } },
        },
      };
      const withContext = owner === "profile with preview Route";
      const switchOrder = hidden === "selector" || hidden === "all";
      const hideRows = hidden !== "none" && hidden !== "selector";
      const hideResolved = hidden === "block and resolved" || hidden === "all";
      const settings = {
        [key]: switchOrder ? "identifier" : "label",
        [key + "_label"]: "pod",
        ...(hideRows && { enabled: false }),
        ...(hideResolved && { show_resolved: false }),
      };
      const telegram = thread ? { thread: settings } : { changes: [{ id: alerts, settings }] };
      const document = { ...profile.document, profile_channels: { telegram } };
      const assignment = { route_channels: { telegram } };
      const saved = route
        ? { ...route, message_profile: { ...route.message_profile, ...assignment } }
        : { ...profile, document };
      await show({
        permissions: withContext ? testers : editors,
        profile,
        route,
        respond: (path, method) => {
          if (withContext && path === routes) return reply(200, { items: [context] });
          if (withContext && path === routeUrl) return reply(200, context);
          return method === "PUT" ? reply(200, { ...saved, etag: '"8"' }) : undefined;
        },
      });
      if (withContext) await page.getByLabelText("Preview on Route").selectOptions(context.id);
      const layer = page.getByLabelText("Settings layer");
      const channel = page.getByLabelText("Channel", { exact: true });
      const message = page.getByLabelText("Message", { exact: true });
      await layer.selectOptions("channel");
      await channel.selectOptions("telegram");
      if (thread) await message.selectOptions("thread");
      else await alertsButton().click();
      const order = key === "order" ? "Firing Alert order" : "Resolved Alert order";
      const label =
        key === "order" ? "Sort firing Alerts by label" : "Sort resolved Alerts by label";
      const panel = page.getByTestId(thread ? "thread-settings" : "block-properties");
      const selector = panel.getByLabelText(order, { exact: true });
      const input = panel.getByLabelText(label, { exact: true });
      await selector.selectOptions("label");
      // An explicit blank remains invalid even if the user later switches
      // the order or turns off the Thread's own Alert rows.
      if ((thread && hideRows) || switchOrder) {
        await input.fill("zone");
        await expect.element(save()).toBeEnabled();
        await input.fill("");
        await expect.element(input).toHaveAttribute("aria-invalid", "true");
      }
      if (switchOrder) await selector.selectOptions("identifier");
      if (hideResolved)
        await panel.getByLabelText("Include resolved Alerts", { exact: true }).selectOptions("no");
      if (hideRows)
        await panel
          .getByLabelText(thread ? "Show Alert rows in replies" : "Show block", { exact: true })
          .selectOptions("no");
      await expect.element(save()).toBeDisabled();
      await channel.selectOptions("mattermost");
      await expect.element(input).not.toBeInTheDocument();
      await layer.selectOptions("common");
      // A hidden Root list still supplies the Thread's unpinned sort order.
      await message.selectOptions(thread ? "root" : "thread");
      await page.getByRole("button", { name: thread ? "Check Thread" : "Check Alerts" }).click();
      await expect.element(layer).toHaveValue("channel");
      await expect.element(channel).toHaveValue("telegram");
      await expect.element(message).toHaveValue(thread ? "thread" : "root");
      await expect.element(input).toHaveFocus();
      await expect.element(input).toHaveAttribute("aria-invalid", "true");
      expect(writes()).toEqual([]);
      for (const letter of "pod") {
        await userEvent.keyboard(letter);
        await expect.element(input).toHaveFocus();
      }
      await expect.element(input).toHaveValue("pod");
      await expect.element(input).toHaveAttribute("aria-invalid", "false");
      if (withContext)
        await expect.element(page.getByLabelText("Preview on Route")).toHaveValue(context.id);
      if (hidden !== "none") {
        await page.getByText("Unsaved changes").click();
        await expect.element(input).not.toBeInTheDocument();
      }
      await save().click();
      await expect.element(page.getByText("Saved.")).toBeVisible();
      expect(writes()).toHaveLength(1);
      expect(writes()[0]).toEqual({
        method: "PUT",
        path: route ? routeUrl : profileUrl,
        match: route?.etag ?? profile.etag,
        body: route
          ? {
              name: route.name,
              group_key: route.group_key,
              matchers: route.matchers,
              policy: route.policy,
              message_profile: assignment,
            }
          : { document },
      });
    },
  );
}

test("only a matching entry on the selected group can reach Thread preview and tests always use Root", async () => {
  const group = alertGroup();
  const another = alertGroup({ id: "AG000000000021" });
  const entry = { id: "TE000000000011", event: "alerts_added", at: "2026-12-01T12:00:00Z" };
  const notice = { ...entry, id: "TE000000000012", event: "ack_timeout" };
  await show({
    permissions: [...testers, "alert-groups:read", "alerts:read"],
    route: opsRoute,
    respond: (path) => {
      if (path === "/api/v1/alert-groups")
        return reply(200, { items: [group, another], next_cursor: null });
      if (path.endsWith("/timeline"))
        return reply(200, {
          items: path.includes(group.id) ? [entry, notice] : [],
          next_cursor: null,
        });
      return undefined;
    },
  });
  await page.getByLabelText("Destination").selectOptions(opsTarget.id);
  await page.getByLabelText("Alert Group", { exact: true }).selectOptions(group.id);
  await expect.element(sendButton()).toBeEnabled();
  await page.getByLabelText("Message", { exact: true }).selectOptions("thread");
  await expect.element(sendButton()).not.toBeInTheDocument();
  await expect
    .element(page.getByRole("option", { name: /TE000000000012/ }))
    .not.toBeInTheDocument();
  const pick = page.getByLabelText("Timeline entry");
  await pick.selectOptions(entry.id);
  await expect.poll(latest).toMatchObject({
    event: "alerts_added",
    timeline_entry_id: entry.id,
    alert_group_id: group.id,
  });
  await page.getByLabelText("Thread event").selectOptions("ack_timeout");
  await expect.element(pick).toHaveValue("");
  await pick.selectOptions(notice.id);
  await expect.poll(latest).toMatchObject({ event: "ack_timeout", timeline_entry_id: notice.id });
  await page.getByLabelText("Alert Group", { exact: true }).selectOptions(another.id);
  await expect.poll(latest).toMatchObject({ event: "ack_timeout", alert_group_id: another.id });
  expect(latest()).not.toHaveProperty("timeline_entry_id");
  await page.getByLabelText("Thread event").selectOptions("republication");
  await expect.poll(latest).toMatchObject({ republication: true, alert_group_id: another.id });
  expect(latest()).not.toHaveProperty("event");
  expect(latest()).not.toHaveProperty("timeline_entry_id");
  await page.getByLabelText("Message", { exact: true }).selectOptions("root");
  await sendButton().click();
  await expect.poll(() => writes().length).toBe(1);
  expect(writes()[0]?.body).toEqual({ profile_draft: latest() });
  for (const key of ["event", "republication", "timeline_entry_id"])
    expect(latest()).not.toHaveProperty(key);
});

test("Page by Mention lists only entries with a reply in the selected channel", async () => {
  const group = alertGroup();
  const entry = {
    at: "2026-12-01T12:00:00Z",
    kind: "escalation",
    event: "paged",
    paged_users: [],
    gateway: null,
    destination_types: ["mattermost"],
  };
  const mattermost = { ...entry, id: "TE000000000001" };
  const telegram = { ...entry, id: "TE000000000002", destination_types: ["telegram"] };
  const items = [
    mattermost,
    telegram,
    { ...entry, id: "TE000000000003", page_kind: "direct_message" },
    { ...entry, id: "TE000000000004", gateway: { id: "CN000000000001", name: "Calls" } },
    { ...entry, id: "TE000000000005", destination_types: [] },
    { ...entry, id: "TE000000000006", destination_types: undefined },
  ];
  await show({
    permissions: [...testers, "alert-groups:read", "alerts:read"],
    route: opsRoute,
    respond: (path) => {
      if (path === "/api/v1/alert-groups") return reply(200, { items: [group], next_cursor: null });
      if (path.endsWith("/timeline")) return reply(200, { items, next_cursor: null });
      return undefined;
    },
  });
  await page.getByLabelText("Alert Group", { exact: true }).selectOptions(group.id);
  await page.getByLabelText("Message", { exact: true }).selectOptions("thread");
  await page.getByLabelText("Thread event").selectOptions("paged");
  const picker = page.getByLabelText("Timeline entry");
  const options = () => Array.from(picker.element().querySelectorAll("option"), (o) => o.value);
  await expect.element(picker).toBeVisible();
  expect(options()).toEqual(["", mattermost.id]);
  await picker.selectOptions(mattermost.id);
  await expect.poll(latest).toMatchObject({ event: "paged", timeline_entry_id: mattermost.id });
  await page.getByLabelText("Channel", { exact: true }).selectOptions("telegram");
  await expect.element(picker).toHaveValue("");
  expect(options()).toEqual(["", telegram.id]);
  await expect.poll(latest).toMatchObject({ event: "paged", channel: "telegram" });
  expect(latest()).not.toHaveProperty("timeline_entry_id");
  await picker.selectOptions(telegram.id);
  await expect.poll(latest).toMatchObject({ event: "paged", timeline_entry_id: telegram.id });
  expect(writes()).toEqual([]);
});

test("template transfer needs both write permissions and template preview", async () => {
  const route = {
    ...opsRoute,
    policy: { ...opsRoute.policy, templates: { root_message: "Saved" } },
  };
  const { client } = await show({ permissions: editors, route });
  const trigger = page.getByRole("button", { name: "Transfer template" });
  await expect.element(trigger).not.toBeInTheDocument();
  seedSession(client, PETR, "admin", testers);
  await expect.element(trigger).toBeEnabled();
  for (const right of ["message-profiles:write", "routes:write"]) {
    seedSession(
      client,
      PETR,
      "admin",
      testers.filter((permission) => permission !== right),
    );
    await expect.element(trigger).not.toBeInTheDocument();
  }
  expect(writes()).toEqual([]);
});

test.each([true, false])(
  "channel settings are visible for a re-enabled list with write access %s",
  async (editable) => {
    const blocks = operations.document.blocks.map((block) =>
      block.id === alerts ? { ...block, settings: { enabled: false } } : block,
    );
    const changes = [{ id: alerts, settings: { enabled: true, limit: 7 } }];
    const profile = {
      ...operations,
      document: { blocks, profile_channels: { mattermost: { changes } } },
    };
    await show({ permissions: editable ? editors : readers, profile });
    await alertsButton().click();
    const effective = page.getByTestId("effective-settings");
    await expect.element(effective.getByText("7", { exact: true })).toBeVisible();
    await expect.element(effective.getByText("Profile channel", { exact: true })).toBeVisible();
    await expect.element(effective.getByRole("spinbutton")).not.toBeInTheDocument();
    if (editable) await expect.element(property("Show block")).toHaveValue("no");
    else await expect.element(save()).not.toBeInTheDocument();
    expect(writes()).toEqual([]);
  },
);

function profileWithLabels() {
  return {
    ...operations,
    document: {
      blocks: operations.document.blocks.map((block) =>
        block.id === alerts
          ? {
              ...block,
              settings: { format: "d", labels: ["pod"], allow: [], show_resolved: false },
            }
          : block,
      ),
    },
  };
}

test.each(["profile", "route"])(
  "a Telegram A override on the %s targets the editable labels in Mattermost",
  async (owner) => {
    const base = profileWithLabels();
    const overrides = { telegram: { changes: [{ id: alerts, settings: { format: "a" } }] } };
    const profile =
      owner === "profile"
        ? { ...base, document: { ...base.document, profile_channels: overrides } }
        : base;
    const route =
      owner === "route"
        ? { ...opsRoute, message_profile: { profile_id: base.id, route_channels: overrides } }
        : undefined;
    await show({ permissions: testers, profile, route });
    await alertsButton().click();
    await property("Alert limit").fill("7");
    await property("Label names").fill("pod\ninstance");
    await expect
      .element(inlineIssue())
      .toMatchTextContent(
        owner === "profile"
          ? "Telegram · Profile channel · Format A"
          : "Telegram · Route channel · Format A",
      );
    await expect.element(property("Alert format")).toHaveValue("d");
    await expect.element(property("Alert format")).toHaveAttribute("aria-invalid", "false");
    await expect.element(property("Label names")).toHaveAttribute("aria-invalid", "true");
    await expect.element(save()).toBeDisabled();
    await page.getByRole("button", { name: "Check Alerts" }).click();
    await expect.element(property("Label names")).toHaveFocus();
    expect(writes()).toEqual([]);
    await property("Label names").fill("pod");
    await expect.element(save()).toBeEnabled();
    await expect.element(property("Alert limit")).toHaveValue(7);
    await expect.element(output()).toBeVisible();
    const body = calls.filter((call) => call.path === preview).at(-1)?.body;
    expect(body).toMatchObject({ channel: "mattermost", profile_id: base.id });
    if (route)
      expect(body).toMatchObject({
        document: base.document,
        route_channels: overrides,
        route_override: { changes: [{ id: alerts, settings: { limit: 7, labels: ["pod"] } }] },
      });
    else
      expect(body).toMatchObject({
        document: {
          profile_channels: overrides,
          blocks: expect.arrayContaining([
            {
              id: alerts,
              kind: "alerts",
              settings: { format: "d", labels: ["pod"], allow: [], show_resolved: false, limit: 7 },
            },
          ]),
        },
      });
  },
);

for (const canPreview of [true, false]) {
  test.each([
    {
      pin: "Telegram",
      overrides: {
        profile_channels: {
          telegram: { changes: [{ id: alerts, settings: { template: "one\ntwo" } }] },
        },
      },
      field: "Alert format",
      ignored: "Alert line template",
      invalid: "a",
      valid: "d",
      message: "Telegram · Profile channel · Formats A and B",
    },
    {
      pin: "Thread",
      overrides: { thread: { format: "a", label_priority: ["pod", "instance"] } },
      field: "Labels per Alert",
      ignored: "Preferred label names",
      invalid: "selected",
      valid: "distinguishing",
      message: "Thread · Format A",
    },
  ])(
    "a $pin pin directs focus to $field with preview permission " + canPreview,
    async ({ overrides, field, ignored, invalid, valid, message }) => {
      const settings = {
        format: "d",
        template: "common",
        labels: "distinguishing",
        label_priority: ["pod"],
      };
      const blocks = operations.document.blocks.map((block) =>
        block.id === alerts ? { ...block, settings } : block,
      );
      const profile = { ...operations, document: { blocks, ...overrides } };
      const updated = {
        ...overrides,
        blocks: blocks.map((block) =>
          block.id === alerts ? { ...block, settings: { ...settings, limit: 7 } } : block,
        ),
      };
      await show({
        permissions: canPreview ? testers : editors,
        profile,
        respond: (_path, method) =>
          method === "PUT" ? reply(200, { ...profile, document: updated, etag: '"4"' }) : undefined,
      });
      if (canPreview) await expect.element(output()).toBeVisible();
      await alertsButton().click();
      await property("Alert limit").fill("7");
      await property(field).selectOptions(invalid);
      await expect.element(inlineIssue()).toMatchTextContent(message);
      await expect.element(property(ignored)).toHaveAttribute("aria-invalid", "false");
      await expect.element(property(field)).toHaveAttribute("aria-invalid", "true");
      await expect.element(output()).not.toBeInTheDocument();
      await expect.element(save()).toBeDisabled();
      await tree().getByRole("button", { name: "Heading" }).click();
      await page.getByRole("button", { name: "Check Alerts" }).click();
      await expect.element(property(field)).toHaveFocus();
      expect(writes()).toEqual([]);
      await property(field).selectOptions(valid);
      await expect.element(inlineIssue()).not.toBeInTheDocument();
      await expect.element(property(field)).toHaveAttribute("aria-invalid", "false");
      if (canPreview) await expect.element(output()).toBeVisible();
      await save().click();
      await expect.element(page.getByText("Saved.")).toBeVisible();
      expect(writes()).toEqual([
        { method: "PUT", path: profileUrl, match: profile.etag, body: { document: updated } },
      ]);
      expect(calls.some((call) => call.path === preview)).toBe(canPreview);
    },
  );
}

test.each(["profile", "route"])(
  "a Telegram-only Description on the %s points back to Show block without preview access",
  async (owner) => {
    const heading = { id: "MB000000000011", kind: "heading", settings: {} };
    const list = { id: alerts, kind: "alerts", settings: { enabled: false, format: "d" } };
    const overrides = {
      telegram: {
        changes: [{ id: alerts, settings: { format: "a" } }],
        blocks: [
          { id: "MB000000000042", kind: "description", settings: { differences: "per_alert" } },
        ],
      },
    };
    const profile = {
      ...operations,
      document: {
        blocks: [heading, list],
        ...(owner === "profile" && { profile_channels: overrides }),
      },
    };
    const route =
      owner === "route"
        ? { ...opsRoute, message_profile: { profile_id: profile.id, route_channels: overrides } }
        : undefined;
    const edit = { id: heading.id, settings: { show_number: false } };
    const local = { changes: [edit, { id: alerts, settings: { enabled: false } }] };
    const document = { ...profile.document, blocks: [{ ...heading, ...edit }, list] };
    const updated = route
      ? { ...route, message_profile: { ...route.message_profile, route_override: local } }
      : { ...profile, document };
    await show({
      permissions: editors,
      profile,
      route,
      respond: (_path, method) =>
        method === "PUT" ? reply(200, { ...updated, etag: '"7"' }) : undefined,
    });
    await property("Show Alert Group number").selectOptions("no");
    await expect.element(save()).toBeEnabled();
    await alertsButton().click();
    await property("Show block").selectOptions("yes");
    await expect
      .element(inlineIssue())
      .toMatchTextContent(
        route ? "Telegram · Route channel · Format A" : "Telegram · Profile channel · Format A",
      );
    await expect.element(property("Show block")).toHaveAttribute("aria-invalid", "true");
    await expect.element(property("Alert format")).toHaveValue("d");
    await expect.element(property("Alert format")).toHaveAttribute("aria-invalid", "false");
    await tree().getByRole("button", { name: "Heading" }).click();
    await expect.element(save()).toBeDisabled();
    await page.getByRole("button", { name: "Check Alerts" }).click();
    await expect.element(property("Show block")).toHaveFocus();
    expect(writes()).toEqual([]);
    await property("Show block").selectOptions("no");
    await expect.element(inlineIssue()).not.toBeInTheDocument();
    await expect.element(save()).toBeEnabled();
    await save().click();
    await expect.element(page.getByText("Saved.")).toBeVisible();
    expect(calls.some((call) => call.path === preview)).toBe(false);
    expect(writes()).toEqual([
      {
        method: "PUT",
        path: route ? routeUrl : profileUrl,
        match: route?.etag ?? profile.etag,
        body: route
          ? {
              name: route.name,
              matchers: route.matchers,
              group_key: route.group_key,
              policy: route.policy,
              message_profile: { route_override: local },
            }
          : { document },
      },
    ]);
  },
);

test.each([true, false])(
  "Telegram inherits only Description visibility with preview permission %s",
  async (canPreview) => {
    const heading = { id: "MB000000000011", kind: "heading", settings: {} };
    const row = { id: alerts, kind: "alerts", settings: { format: "d" } };
    const description = {
      id: "MB000000000042",
      kind: "description",
      settings: { enabled: false, differences: "first", template: "Queue details" },
    };
    const blocks = [heading, row, description];
    const changes = [
      { id: alerts, settings: { format: "a", enabled: true } },
      { id: description.id, settings: { differences: "per_alert" } },
    ];
    const profile = {
      ...operations,
      document: { blocks, profile_channels: { telegram: { changes } } },
    };
    const updated = {
      ...profile.document,
      blocks: [{ ...heading, settings: { show_number: false } }, row, description],
    };
    await show({
      permissions: canPreview ? testers : editors,
      profile,
      respond: (path, method) => {
        if (path === preview) return reply(200, profilePreview("Queue", blocks));
        if (method === "PUT") return reply(200, { ...profile, document: updated, etag: '"4"' });
        return undefined;
      },
    });
    if (canPreview) await expect.element(output()).toBeVisible();
    await property("Show Alert Group number").selectOptions("no");
    await tree()
      .getByRole("button", { name: /^Description/ })
      .click();
    const visible = property("Show block");
    await visible.selectOptions("yes");
    await expect.element(save()).toBeDisabled();
    await expect.element(inlineIssue()).toMatchTextContent("Telegram · Profile channel · Format A");
    await expect.element(property("When values differ")).toHaveValue("first");
    await expect.element(property("When values differ")).toHaveAttribute("aria-invalid", "false");
    await expect.element(property("Template")).toHaveValue("Queue details");
    await alertsButton().click();
    await page.getByRole("button", { name: "Check Description" }).click();
    await expect.element(visible).toHaveFocus();
    await expect.element(visible).toHaveAttribute("aria-invalid", "true");
    expect(writes()).toEqual([]);
    await visible.selectOptions("no");
    await expect.element(visible).toHaveAttribute("aria-invalid", "false");
    await expect.element(inlineIssue()).not.toBeInTheDocument();
    if (canPreview) await expect.element(output()).toBeVisible();
    await save().click();
    await expect.element(page.getByText("Saved.")).toBeVisible();
    expect(writes()).toEqual([
      { method: "PUT", path: profileUrl, match: profile.etag, body: { document: updated } },
    ]);
    expect(calls.some((call) => call.path === preview)).toBe(canPreview);
  },
);

test.each([true, false])(
  "Thread A prevents an incompatible save with preview permission %s",
  async (canPreview) => {
    const base = profileWithLabels();
    const profile = { ...base, document: { ...base.document, thread: { format: "a" } } };
    await show({ permissions: canPreview ? testers : editors, profile });
    await alertsButton().click();
    await property("Label names").fill("pod\ninstance");
    await expect.element(inlineIssue()).toMatchTextContent("Thread · Format A");
    await expect.element(property("Label names")).toHaveAttribute("aria-invalid", "true");
    await expect.element(property("Alert format")).toHaveAttribute("aria-invalid", "false");
    await expect.element(save()).toBeDisabled();
    await expect.element(output()).not.toBeInTheDocument();
    await property("Show block").selectOptions("no");
    await expect.element(inlineIssue()).toMatchTextContent("Thread · Format A");
    await expect.element(save()).toBeDisabled();
    await property("Label names").fill("pod");
    await expect.element(save()).toBeEnabled();
    await expect.element(property("Show block")).toHaveValue("no");
    expect(writes()).toEqual([]);
    if (!canPreview) expect(calls.some((call) => call.path === preview)).toBe(false);
  },
);

test("a colliding alias persists across selections and prevents writes until the key is complete", async () => {
  const blocks = operations.document.blocks.map((block) =>
    block.id === groupLabels
      ? { ...block, settings: { source: "group", aliases: { pod: "Pod", other: "Pod ID" } } }
      : block,
  );
  await show({ permissions: editors, profile: { ...operations, document: { blocks } } });
  const selectGroup = tree().getByRole("button", { name: "Group Labels" });
  await selectGroup.click();
  const key = property("Original name").nth(1);
  await key.fill("");
  await userEvent.keyboard("pod");
  await expect.element(key).toHaveValue("pod");
  await expect.element(inlineIssue()).toMatchTextContent("already has a display value");
  await expect.element(save()).toBeDisabled();
  await alertsButton().click();
  await expect.element(save()).toBeDisabled();
  await selectGroup.click();
  await expect.element(key).toHaveValue("pod");
  await key.click();
  await userEvent.keyboard("{End}_id");
  await expect.element(key).toHaveValue("pod_id");
  await expect.element(save()).toBeEnabled();
  await save().click();
  await expect.poll(() => writes().length).toBe(1);
  expect(writes()[0]?.body).toMatchObject({
    document: {
      blocks: expect.arrayContaining([
        {
          id: groupLabels,
          kind: "labels",
          settings: { source: "group", aliases: { pod: "Pod", pod_id: "Pod ID" } },
        },
      ]),
    },
  });
});

test("adding and removing a block by ID restores the original draft", async () => {
  await show({ permissions: editors });
  await tree().getByLabelText("Add block").selectOptions("description");
  await property("When values differ").selectOptions("per_alert");
  await expect.element(save()).toBeEnabled();
  await page.getByRole("button", { name: "Remove block" }).click();
  await expect.element(tree().getByRole("button", { name: "Description" })).not.toBeInTheDocument();
  await expect.element(save()).toBeDisabled();
  expect(writes()).toEqual([]);
});

test("a refused Route edit keeps sparse properties and focuses the submitted occurrence after a move", async () => {
  await show({
    route: opsRoute,
    permissions: editors,
    respond: (_path, method) =>
      method === "PUT"
        ? reply(
            422,
            problem(422, {
              errors: [
                {
                  pointer: "/message_profile/route_override/changes/0/settings/caption",
                  code: "invalid_format",
                },
              ],
            }),
          )
        : undefined,
  });
  await tree().getByRole("button", { name: "Common Labels" }).click();
  await property("Block caption").fill("Queue");
  await move();
  await tree().getByRole("button", { name: "Alerts" }).click();
  await save().click();
  await page.getByRole("button", { name: "Check Common Labels" }).click();
  await expect.element(property("Block caption")).toHaveValue("Queue");
  await expect.element(property("Block caption")).toHaveAttribute("aria-invalid", "true");
  await expect.element(property("Block caption")).toHaveFocus();
  await expect.element(save()).toBeDisabled();
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({
    method: "PUT",
    path: routeUrl,
    match: opsRoute.etag,
    body: {
      message_profile: {
        route_override: {
          order: [groupLabels, commonLabels, alerts],
          thread: { show_resolved: false },
          changes: [
            {
              id: commonLabels,
              settings: { caption: "Queue", allow: [], repeat: true, bold_names: false },
            },
          ],
        },
      },
    },
  });
  await property("Block caption").fill("Fixed");
  await expect.element(save()).toBeEnabled();
  expect(writes()).toHaveLength(1);
});

test("revoking Link rule access during preflight keeps the draft and stops the write", async () => {
  const check = delayedReply();
  const id = "KR000000000001";
  const block = { id: "MB000000000020", kind: "links", settings: { rules: [id] } };
  const blocks = [...operations.document.blocks];
  blocks.splice(4, 0, block);
  const profile = { ...operations, document: { blocks } };
  let reads = 0;
  const permissions: Permission[] = [...editors, "link-rules:read"];
  const { client } = await show({
    permissions,
    profile,
    respond: (path, method) => {
      if (path === "/api/v1/link-rules")
        return reply(200, { items: [{ id, name: "Explore" }], next_cursor: null });
      if (path === profileUrl && method === "GET" && ++reads === 2) return check.response;
      return undefined;
    },
  });
  await tree().getByRole("button", { name: "Links" }).click();
  await expect.element(page.getByRole("checkbox", { name: "Explore" })).toBeChecked();
  await property("Link placement").selectOptions("label");
  await save().click();
  await expect.poll(() => reads).toBe(2);
  seedSession(client, PETR, "admin", editors);
  await expect.element(save()).not.toBeInTheDocument();
  await expect.element(page.getByText("Explore")).not.toBeInTheDocument();
  await expect.element(page.getByText(/Reading Link rules is required/)).toBeVisible();
  check.finish(reply(200, profile));
  await expect.poll(() => client.isMutating()).toBe(0);
  expect(writes()).toEqual([]);
  seedSession(client, PETR, "admin", permissions);
  await expect.element(property("Link placement")).toHaveValue("label");
  await expect.element(save()).toBeEnabled();
});

test("reconnecting after an offline test never sends the previous sample", async () => {
  const { client } = await show({ permissions: testers, route: opsRoute });
  await page.getByLabelText("Destination").selectOptions(opsTarget.id);
  await expect.element(sendButton()).toBeEnabled();
  onlineManager.setOnline(false);
  await sendButton().click();
  await expect.element(page.getByRole("alert")).toMatchTextContent("offline");
  expect(client.isMutating()).toBe(0);
  await page.getByLabelText("Language").selectOptions("ru");
  onlineManager.setOnline(true);
  await client.resumePausedMutations();
  await expect.element(sendButton()).toBeEnabled();
  expect(writes()).toEqual([]);
  await sendButton().click();
  await expect.element(page.getByText("Sent to Ops")).toBeVisible();
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({
    method: "POST",
    path: send,
    body: { profile_draft: { language: "ru" } },
  });
});

test.each(["profile", "route"])(
  "leaving after an offline %s save discards the action",
  async (owner) => {
    const options = { permissions: editors, route: owner === "route" ? opsRoute : undefined };
    const { client, view } = await show(options);
    await move();
    onlineManager.setOnline(false);
    await save().click();
    await expect.element(page.getByRole("alert")).toMatchTextContent("offline");
    expect(client.isMutating()).toBe(0);
    await view.unmount();
    onlineManager.setOnline(true);
    await client.resumePausedMutations();
    expect(writes()).toEqual([]);
    await show(options);
    await move();
    await save().click();
    await expect.poll(() => writes().length).toBe(1);
    expect(writes()[0]).toMatchObject({
      method: "PUT",
      path: owner === "route" ? routeUrl : profileUrl,
    });
  },
);

test("an inheritor without Route differences becomes clean again after resetting the order", async () => {
  await show({
    permissions: editors,
    route: { ...opsRoute, message_profile: { profile_id: null } },
  });
  await move();
  await tree().getByRole("button", { name: "Inherit order" }).click();
  await expect.element(save()).toBeDisabled();
  await expect.element(page.getByText("Unsaved changes")).not.toBeInTheDocument();
  expect(writes()).toEqual([]);
});

test.each(["group", "common"])("Custom text preserves the literal %s", async (text) => {
  const block = { id: "MB000000000070", kind: "custom_text", settings: { text } };
  const blocks = [...operations.document.blocks];
  blocks.splice(1, 0, block);
  await show({ profile: { ...operations, document: { blocks } } });
  await tree().getByRole("listitem").nth(1).getByRole("button").click();
  await expect
    .element(page.getByTestId("block-properties").getByText(text, { exact: true }))
    .toBeVisible();
});

const reversed = [commonLabels, alerts, groupLabels];
function documentOrder(ids: string[]) {
  const blocks = operations.document.blocks;
  return [
    ...blocks.slice(0, 1),
    ...ids.flatMap((id) => blocks.filter((block) => block.id === id)),
    ...blocks.slice(-2),
  ];
}

function middles(container: ReturnType<typeof tree>) {
  return Array.from(container.element().querySelectorAll("[data-block]"), (item) =>
    item.getAttribute("data-block"),
  ).slice(1, 4);
}

const output = () => page.getByTestId("profile-preview");

function delayedReply() {
  let finish!: (response: Response) => void;
  const response = new Promise<Response>((resolve) => {
    finish = resolve;
  });
  return { response, finish };
}

test.each([
  { first: "comparison", resume: true },
  { first: "list", resume: true },
  { first: "comparison", resume: false },
])(
  "the $first detects a changed Destination and preserves the transfer draft (resume $resume)",
  async ({ first, resume }) => {
    const notice = "Pager notice";
    const route = {
      ...opsRoute,
      policy: { ...opsRoute.policy, templates: { ack_timeout_notice: notice } },
    };
    const old = delayedReply();
    const changed = { ...opsTarget, name: "On call", etag: '"8"' };
    let current: typeof opsTarget | typeof changed = opsTarget;
    const templates = "/api/v1/template-previews";
    const comparisons = () => calls.filter((call) => call.path === templates);
    const { client } = await show({
      route,
      permissions: testers,
      respond: (path) => {
        if (path === targets) return reply(200, { items: [current], next_cursor: null });
        if (path === targets + "/" + opsTarget.id) return reply(200, current);
        if (path === templates)
          return reply(200, { valid: true, output: notice, sample: "example", format: "markdown" });
        const body = latest();
        if (path === preview && body && typeof body === "object" && "event" in body) {
          if (current === opsTarget) return old.response;
          return reply(200, {
            ...profilePreview(notice),
            profile_etag: operations.etag,
            thread_event: { kind: "ack_timeout", degraded: false, notice },
          });
        }
        return undefined;
      },
    });
    const destination = page.getByLabelText("Destination", { exact: true });
    await destination.selectOptions(opsTarget.id);
    await sendButton().click();
    await expect.element(page.getByText("Sent to Ops")).toBeVisible();
    await expect.poll(() => client.isFetching()).toBe(0);
    await page.getByRole("button", { name: "Transfer template" }).click();
    const dialog = page.getByRole("dialog");
    const name = dialog.getByLabelText("Profile name", { exact: true });
    await name.fill("Night shift");
    await expect.poll(latest).toMatchObject({
      destination_etag: opsTarget.etag,
      event: "ack_timeout",
    });
    current = changed;
    if (first === "comparison") old.finish(reply(412, problem(412)));
    else await client.refetchQueries({ queryKey: [targets] });
    const picker = dialog.getByLabelText("Destination", { exact: true });
    await expect.element(picker).toHaveValue("changed");
    if (first === "list") old.finish(reply(412, problem(412)));
    await expect
      .element(dialog.getByRole("alert"))
      .toMatchTextContent("Choose a Destination again");
    await expect.element(name).toHaveValue("Night shift");
    await expect.element(output()).not.toBeInTheDocument();
    await expect.element(page.getByText("Sent to Ops")).not.toBeInTheDocument();
    const create = dialog.getByRole("button", { name: "Save independent profile" });
    await expect.element(create).not.toBeInTheDocument();
    await expect.element(dialog.getByRole("option", { name: "On call" })).toBeInTheDocument();
    expect(comparisons()).toHaveLength(1);
    if (resume) {
      await picker.selectOptions(changed.id);
      await expect.element(create).toBeEnabled();
      await expect.element(name).toHaveValue("Night shift");
      expect(comparisons()).toHaveLength(2);
      const previews = calls.filter((call) => call.path === preview).map((call) => call.body);
      expect(previews).toContainEqual(
        expect.objectContaining({ destination_etag: changed.etag, event: "ack_timeout" }),
      );
    }
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect.element(destination).toHaveValue(resume ? changed.id : "changed");
    if (resume) await expect.element(output()).toBeVisible();
    else {
      await expect.element(output()).not.toBeInTheDocument();
      await expect.element(sendButton()).not.toBeInTheDocument();
    }
    await expect.element(page.getByText(/^Sent to /)).not.toBeInTheDocument();
    expect(writes().filter((call) => call.path !== templates)).toMatchObject([{ path: send }]);
  },
);

test.each(["version", "default"] as const)(
  "a changed parent %s after local transfer invalidates the pending disable, even with an older successful GET",
  async (change) => {
    const line = "Pod {{ .Labels.pod }}";
    const route: Route = {
      ...opsRoute,
      message_profile: { ...opsRoute.message_profile, profile_id: null },
      policy: { ...opsRoute.policy, templates: { line } },
    };
    const settings = { format: "d", template: line, enabled: true };
    const saved: Route = {
      ...route,
      etag: '"2"',
      message_profile: {
        ...route.message_profile,
        route_override: {
          ...route.message_profile?.route_override,
          changes: [
            ...(route.message_profile?.route_override?.changes ?? []),
            { id: alerts, settings },
          ],
        },
      },
    };
    const result = profilePreview(
      line,
      operations.document.blocks.map((item) => (item.id === alerts ? { ...item, settings } : item)),
    );
    result.profile_etag = operations.etag;
    const section = result.sections.find((item) => item.id === alerts);
    if (!section) throw new Error("Missing Alerts section");
    section.template = { slot: "line", substituted: false };
    const check = delayedReply();
    let checking = false;
    let waiting = false;
    let current = route;
    let defaultId = operations.id;
    const { client } = await show({
      route,
      directId: route.id,
      permissions: testers,
      defaultId: () => defaultId,
      respond: (path, method) => {
        if (path === routeUrl) {
          if (method === "PUT") current = saved;
          return reply(200, current);
        }
        if (path === preview) return reply(200, result);
        if (path === "/api/v1/template-previews")
          return reply(200, {
            output: line,
            format: "markdown",
            sample: "example",
            valid: true,
            errors: [],
          });
        if (path === profileUrl && checking) {
          if (waiting) return reply(200, { ...operations, etag: '"4"' });
          waiting = true;
          return check.response;
        }
        return undefined;
      },
    });
    await page.getByRole("button", { name: "Transfer template" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabelText("Transfer to").selectOptions("local");
    await dialog.getByRole("button", { name: "Save settings on this Route" }).click();
    const disable = dialog.getByRole("button", {
      name: "Disable the Route template for Alert line",
    });
    await expect.element(disable).toBeEnabled();
    await expect.poll(() => client.isFetching()).toBe(0);
    checking = true;
    await disable.click();
    await expect.poll(() => waiting).toBe(true);
    if (change === "default") defaultId = detailed.id;
    await client.refetchQueries({
      queryKey:
        change === "default"
          ? getListMessageProfilesQueryKey()
          : getGetMessageProfileQueryKey(operations.id),
    });
    await expect.element(dialog.getByRole("alert")).toMatchTextContent("restart the comparison");
    check.finish(reply(200, operations));
    await expect.poll(() => client.isMutating()).toBe(0);
    await expect.element(disable).toBeDisabled();
    const updates = calls.filter((call) => call.method === "PUT");
    expect(updates).toHaveLength(1);
    expect(updates[0]?.body).toMatchObject({ policy: { templates: { line } } });
  },
);

test("a background profile change cancels a Route save even if its earlier check returns the old profile", async () => {
  const check = delayedReply();
  let reads = 0;
  const { client } = await show({
    permissions: editors,
    route: opsRoute,
    respond: (path, method) => {
      if (path !== profileUrl || method !== "GET") return undefined;
      reads++;
      if (reads === 2) return check.response;
      if (reads === 1) return reply(200, operations);
      return reply(200, {
        ...operations,
        etag: '"4"',
        document: { ...operations.document, blocks: documentOrder(reversed) },
      });
    },
  });
  await move();
  await save().click();
  await expect.poll(() => reads).toBe(2);
  await client.refetchQueries({ queryKey: getGetMessageProfileQueryKey(operations.id) });
  await expect.element(page.getByRole("alert")).toMatchTextContent("Your draft is still here");
  check.finish(reply(200, operations));
  await expect.poll(() => client.isMutating()).toBe(0);
  expect(writes()).toEqual([]);
  await expect.element(page.getByText("Unsaved changes")).toBeVisible();
  await expect.element(save()).toBeDisabled();
  expect(middles(tree())).toEqual([groupLabels, commonLabels, alerts]);
});

const moved = [groupLabels, commonLabels, alerts];

function savedParent(route: Route | undefined, order: string[], etag: string) {
  if (!route)
    return {
      ...operations,
      document: { ...operations.document, blocks: documentOrder(order) },
      etag,
    };
  return {
    ...route,
    message_profile: {
      ...route.message_profile,
      route_override: { ...route.message_profile?.route_override, order },
    },
    etag,
  };
}

test.each([
  { owner: "profile", timing: "before" },
  { owner: "profile", timing: "after" },
  { owner: "route", timing: "before" },
  { owner: "route", timing: "after" },
])(
  "an old preview 412 arriving $timing a successful $owner response cannot block the next edit",
  async ({ owner, timing }) => {
    const route = owner === "route" ? opsRoute : undefined;
    const oldPreview = delayedReply();
    const put = delayedReply();
    let previews = 0;
    const { client } = await show({
      route,
      directId: route?.id ?? operations.id,
      permissions: testers,
      respond: (path, method) => {
        if (method === "PUT") return put.response;
        if (path === preview) {
          previews++;
          if (previews === 2) return oldPreview.response;
        }
        return undefined;
      },
    });
    await expect.element(output()).toBeVisible();
    await move();
    await save().click();
    await expect.poll(() => writes().length).toBe(1);
    await expect.poll(() => previews).toBe(2);
    if (timing === "before") {
      oldPreview.finish(reply(412, problem(412)));
      await expect.element(page.getByRole("alert")).toMatchTextContent("Your draft is still here");
    }
    put.finish(reply(200, savedParent(route, moved, '"5"')));
    await expect.element(page.getByText("Saved.")).toBeVisible();
    await expect.element(output()).toBeVisible();
    if (timing === "after") {
      oldPreview.finish(reply(412, problem(412)));
      await oldPreview.response;
    }
    await expect.poll(() => client.isFetching()).toBe(0);
    await move();
    await expect.element(output()).toBeVisible();
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
    await expect.element(save()).toBeEnabled();
    expect(calls.filter((call) => call.path === preview).at(-1)?.body).toMatchObject(
      route ? { route_etag: '"5"', profile_etag: operations.etag } : { profile_etag: '"5"' },
    );
    expect(writes()).toHaveLength(1);
  },
);

test.each(["route", "profile"])(
  "two saves from a direct %s alias use successive ETags",
  async (owner) => {
    const route = owner === "route" ? { ...opsRoute, id: "RT00000000001N" } : undefined;
    const target = route ?? operations;
    const directId = target.id.toLowerCase().replaceAll("0", "o").replaceAll("1", "l");
    const prefix = (route ? routes : catalogue) + "/";
    const path = prefix + target.id;
    const direct = prefix + directId;
    const twice = [commonLabels, groupLabels, alerts];
    const { client } = await show({
      route,
      directId,
      permissions: editors,
      respond: (url, method) => {
        if (url !== direct && url !== path) return undefined;
        const count = writes().length;
        if (count === 0) return reply(200, target);
        if (method === "PUT" && url !== path) return reply(400, problem(400));
        return reply(
          200,
          count === 1 ? savedParent(route, moved, '"5"') : savedParent(route, twice, '"6"'),
        );
      },
    });
    await move();
    expect(calls.some((call) => call.path === direct && call.method === "GET")).toBe(true);
    await save().click();
    await expect.element(page.getByText("Saved.")).toBeVisible();
    await move();
    await save().click();
    await expect.element(page.getByText("Saved.")).toBeVisible();
    expect(writes()).toMatchObject([
      { method: "PUT", path, match: target.etag },
      { method: "PUT", path, match: '"5"' },
    ]);
    for (const key of [direct, path]) {
      expect(client.getQueryData([key])).toMatchObject({ id: target.id, etag: '"6"' });
    }
    expect(middles(tree())).toEqual(twice);
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  },
);

test.each(["profile channel", "preview Route"])(
  "a %s override leaves the displayed profile order editable",
  async (layer) => {
    const channelOrder = layer === "profile channel";
    const profile = {
      ...operations,
      document: {
        ...operations.document,
        ...(channelOrder && { profile_channels: { mattermost: { order: reversed } } }),
      },
    };
    const route = {
      ...opsRoute,
      message_profile: { profile_id: profile.id, route_override: { order: reversed } },
    };
    const updated = {
      ...profile.document,
      blocks: documentOrder([alerts, groupLabels, commonLabels]),
    };
    await show({
      profile,
      permissions: testers,
      respond: (path, method) => {
        if (path === routes) return reply(200, { items: [route] });
        if (path === routeUrl) return reply(200, route);
        if (path === preview)
          return reply(200, profilePreview("Reversed", documentOrder(reversed)));
        if (path === profileUrl && method === "PUT")
          return reply(200, { ...profile, document: updated, etag: '"4"' });
        return undefined;
      },
    });
    if (!channelOrder) await page.getByLabelText("Preview on Route").selectOptions(route.id);
    await expect.element(output()).toBeVisible();
    expect(middles(tree())).toEqual([groupLabels, alerts, commonLabels]);
    expect(middles(output())).toEqual(reversed);
    await tree().getByRole("button", { name: "Alerts" }).click();
    if (channelOrder) await userEvent.keyboard("{Alt>}{ArrowUp}{/Alt}");
    else await tree().getByRole("button", { name: "Move up" }).click();
    await expect.element(output()).toBeVisible();
    expect(middles(tree())).toEqual([alerts, groupLabels, commonLabels]);
    expect(middles(output())).toEqual(reversed);
    await expect.element(tree().getByRole("button", { name: "Move up" })).toBeDisabled();
    await expect.element(tree().getByRole("status")).toMatchTextContent("different order");
    const last = calls.filter((call) => call.path === preview).at(-1);
    expect(last?.body).toEqual(
      expect.objectContaining({
        document: updated,
        ...(!channelOrder && { route_override: route.message_profile.route_override }),
      }),
    );
    await save().click();
    await expect.element(page.getByText("Saved.")).toBeVisible();
    expect(writes()).toEqual([
      { method: "PUT", path: profileUrl, match: profile.etag, body: { document: updated } },
    ]);
  },
);

test("a Route move uses its displayed inherited order and omits channel additions from its common PUT", async () => {
  const addition = { id: "MB000000000071", kind: "custom_text", settings: { text: "Only here" } };
  const profile = {
    ...operations,
    document: {
      ...operations.document,
      profile_channels: {
        mattermost: { order: reversed, blocks: [addition] },
      },
    },
  };
  const route = { ...opsRoute, message_profile: { profile_id: profile.id } };
  const reordered = [alerts, commonLabels, groupLabels];
  let selected = reversed;
  await show({
    profile,
    permissions: testers,
    route,
    respond: (path) => {
      if (path !== preview) return undefined;
      const blocks = documentOrder(selected);
      blocks.splice(4, 0, addition);
      return reply(200, profilePreview("Channel", blocks));
    },
  });
  await expect.element(output()).toBeVisible();
  expect(middles(tree())).toEqual(reversed);
  await expect.element(tree().getByText("Blocks from other layers")).toBeVisible();
  const extra = tree()
    .element()
    .querySelector('[data-block="' + addition.id + '"]');
  expect(extra?.hasAttribute("aria-keyshortcuts")).toBe(false);
  await tree().getByRole("button", { name: "Alerts" }).click();
  selected = reordered;
  await tree().getByRole("button", { name: "Move up" }).click();
  await expect.element(output()).toBeVisible();
  expect(middles(tree())).toEqual(reordered);
  expect(middles(output())).toEqual(reordered);
  const local = { order: reordered };
  expect(calls.filter((call) => call.path === preview).at(-1)?.body).toMatchObject({
    document: profile.document,
    route_override: local,
  });
  await save().click();
  await expect.poll(() => writes().length).toBe(1);
  expect(writes()[0]).toMatchObject({
    path: routeUrl,
    method: "PUT",
    match: route.etag,
    body: {
      message_profile: { route_override: local },
    },
  });
});

test.each(["standalone", "Route"])(
  "%s readers get one guide next to the page heading",
  async (entry) => {
    const route = entry === "Route" ? opsRoute : undefined;
    await show({ route, directId: route?.id ?? operations.id });
    await expect.element(tree()).toBeVisible();
    const title = page.getByTestId("page-title");
    await expect
      .element(title.getByRole("heading", { level: 1 }))
      .toHaveTextContent(route ? "Message layout · Route " + route.name : operations.name);
    await expect
      .element(title.getByRole("link", { name: "Guide: Message profiles (opens in a new tab)" }))
      .toHaveAttribute("data-docs", "page.message_profiles");
    expect(page.getByRole("link", { name: /^Guide: / }).elements()).toHaveLength(1);
    await expect.element(save()).not.toBeInTheDocument();
    const scope = page.getByTestId("profile-scope");
    await expect
      .element(scope)
      .toHaveTextContent(
        route
          ? `Message settings on Route ${route.name} are read-only.`
          : `The ${operations.name} profile is read-only.`,
      );
    await expect.element(scope).not.toMatchTextContent(/Save|Preview|test/);
    await i18n.changeLanguage("ru");
    await expect
      .element(scope)
      .toHaveTextContent(
        route
          ? `Настройки сообщений на маршруте «${route.name}» доступны только для чтения.`
          : `Профиль «${operations.name}» доступен только для чтения.`,
      );
    await expect.element(scope).not.toMatchTextContent(/Сохран|предпросмотр|проверку/);
    expect(writes()).toEqual([]);
  },
);

test.each(["before activation", "without permission"])(
  "a direct Route link %s keeps its heading and explanation",
  async (state) => {
    const pending = state === "before activation";
    await show({
      route: opsRoute,
      directId: opsRoute.id,
      permissions: pending ? readers : ["routes:read"],
      ready: !pending,
    });
    await expect
      .element(page.getByText(pending ? /Message profiles are unavailable/ : /No access/))
      .toBeVisible();
    await expect
      .element(page.getByTestId("page-title").getByRole("heading", { level: 1 }))
      .toHaveTextContent("Message layout · Route " + opsRoute.name);
    await expect.element(page.getByRole("link", { name: /^Guide: / })).not.toBeInTheDocument();
    expect(calls.map((call) => call.path)).toEqual([routeUrl]);
  },
);

test.each([false, null])(
  "ready=%s blocks all profile requests even on a direct link",
  async (ready) => {
    await show({ ready, permissions: testers });
    await expect.element(page.getByText(/Message profiles are unavailable/)).toBeVisible();
    await expect.element(page.getByTestId("docs-link")).not.toBeInTheDocument();
    expect(calls).toEqual([]);
  },
);

test("omission on a Route never implies inheritance", async () => {
  await show({ route: { ...opsRoute, message_profile: undefined }, permissions: testers });
  await expect.element(page.getByText(/Message profiles are unavailable/)).toBeVisible();
  expect(calls).toEqual([]);
});

test("a direct link still requires profile read access", async () => {
  await show({ permissions: ["templates:preview", "routes:read", "routes:write"] });
  await expect.element(page.getByText("No access")).toBeVisible();
  await expect.element(page.getByTestId("docs-link")).not.toBeInTheDocument();
  expect(calls).toEqual([]);
});

test("a reader sees sources and fixed positions without preview, sample, save or test traffic", async () => {
  await show({ route: opsRoute });
  await tree().getByRole("button", { name: "Common Labels" }).click();
  const properties = page.getByTestId("block-properties");
  await expect.element(properties).toMatchTextContent(commonLabels);
  await expect.element(properties).toMatchTextContent("Message profile");
  await expect.element(properties).toMatchTextContent("Route");
  await expect.element(save()).not.toBeInTheDocument();
  await expect.element(sendButton()).not.toBeInTheDocument();
  expect(calls.map((call) => call.path)).toEqual([catalogue, profileUrl]);
});

test("read and preview alone allow an example, without a Route, real sample or Destination", async () => {
  await show({ permissions: [read, "templates:preview", "alerts:read", "destinations:test"] });
  await expect.element(page.getByTestId("profile-preview")).toBeVisible();
  await expect
    .element(page.getByTestId("profile-scope"))
    .toHaveTextContent(
      `The ${operations.name} profile is read-only. Preview shows how the message looks in the selected channel.`,
    );
  await expect.element(page.getByLabelText("Preview on Route")).not.toBeInTheDocument();
  await expect.element(page.getByLabelText("Alert Group")).not.toBeInTheDocument();
  await expect.element(page.getByLabelText("Destination")).not.toBeInTheDocument();
  await expect.element(sendButton()).not.toBeInTheDocument();
  expect(calls.map((call) => call.path)).toEqual([catalogue, profileUrl, preview]);
  expect(writes()).toEqual([]);
});

test("an explicit Link rule in a Route channel requires read access", async () => {
  await show({
    permissions: testers,
    route: {
      ...opsRoute,
      message_profile: {
        profile_id: operations.id,
        route_channels: {
          bridge: {
            blocks: [
              { id: "MB000000000021", kind: "links", settings: { rules: ["LR000000000012"] } },
            ],
          },
        },
      },
    },
  });
  await expect.element(tree()).toBeVisible();
  await expect.element(save()).not.toBeInTheDocument();
  await expect.element(sendButton()).not.toBeInTheDocument();
  expect(calls.map((call) => call.path)).toEqual([catalogue, profileUrl]);
});

test("target read access permits a preview, not a send", async () => {
  await show({
    permissions: [...readers, "templates:preview", "destinations:read", "alert-groups:read"],
    route: opsRoute,
  });
  await page.getByLabelText("Destination").selectOptions(opsTarget.id);
  await expect.poll(() => calls.at(-1)?.body).toMatchObject({ destination_id: opsTarget.id });
  await expect.element(page.getByTestId("profile-preview")).toBeVisible();
  await expect
    .element(page.getByTestId("profile-scope"))
    .toHaveTextContent(
      `Message settings on Route ${opsRoute.name} are read-only. Preview shows how the message looks in the selected channel.`,
    );
  await expect.element(sendButton()).not.toBeInTheDocument();
  expect(calls.some(({ path }) => path.includes("alert-groups"))).toBe(false);
  expect(writes()).toEqual([]);
});

test("filtering to marked Destinations clears a previous ordinary choice without sending", async () => {
  const marked = { ...opsTarget, id: "DS000000000010", name: "Sandbox", is_test: true };
  await show({
    permissions: testers,
    respond: (path) =>
      path === targets ? reply(200, { items: [opsTarget, marked], next_cursor: null }) : undefined,
  });
  const select = page.getByLabelText("Destination", { exact: true });
  await select.selectOptions(opsTarget.id);
  await expect.element(sendButton()).toBeEnabled();
  await page.getByLabelText("Show tests only").click();
  await expect.element(select).toHaveValue("");
  await expect
    .element(page.getByRole("option", { name: "Ops", exact: true }))
    .not.toBeInTheDocument();
  await select.selectOptions("Test · Sandbox");
  await expect.poll(() => latest()).toMatchObject({ destination_id: marked.id });
  expect(writes()).toEqual([]);
});

test("a marked test uses the preview draft unchanged. Editing its order drops the old result", async () => {
  await show({ permissions: testers, route: opsRoute });
  await page.getByLabelText("Destination").selectOptions(opsTarget.id);
  await expect.element(sendButton()).toBeEnabled();
  expect(writes()).toEqual([]);
  const request = calls.filter(({ path }) => path === preview).at(-1)?.body;
  await sendButton().click();
  await expect.element(page.getByText("Sent to Ops")).toBeVisible();
  expect(writes()).toHaveLength(1);
  expect(writes()[0]?.body).toEqual({ profile_draft: request });
  await move();
  await expect.element(sendButton()).toBeEnabled();
  await expect.element(page.getByText("Sent to Ops")).not.toBeInTheDocument();
  expect(writes()).toHaveLength(1);
});

test.each(["profile", "route"])(
  "a refreshed %s Destination must be chosen again and cannot rename an earlier result",
  async (entry) => {
    const changed = { ...opsTarget, name: "On call", etag: '"8"' };
    let current: typeof opsTarget | typeof changed = opsTarget;
    const { client } = await show({
      permissions: testers,
      route: entry === "route" ? opsRoute : undefined,
      respond: (path) => {
        if (path === targets) return reply(200, { items: [current], next_cursor: null });
        if (path === targets + "/" + opsTarget.id) return reply(200, current);
        return undefined;
      },
    });
    const select = page.getByLabelText("Destination");
    await select.selectOptions(opsTarget.id);
    await sendButton().click();
    await expect.element(page.getByText("Sent to Ops")).toBeVisible();
    await expect.poll(() => client.isFetching()).toBe(0);
    current = changed;
    await client.refetchQueries({ queryKey: [targets] });
    await expect.element(page.getByRole("alert")).toMatchTextContent("Choose a Destination again");
    await expect.element(output()).not.toBeInTheDocument();
    await expect.element(sendButton()).not.toBeInTheDocument();
    await expect.element(page.getByText(/^Sent to /)).not.toBeInTheDocument();
    await select.selectOptions(opsTarget.id);
    await expect.element(sendButton()).toBeEnabled();
    const drafts = calls.filter((call) => call.path === preview);
    expect(drafts.at(-1)?.body).toMatchObject({ destination_etag: changed.etag });
    await expect.element(page.getByText("Sent to On call")).not.toBeInTheDocument();
    expect(writes()).toHaveLength(1);
  },
);

test.each(["before preview", "before test", "during test"])(
  "a Destination revision change %s discards only the choice and never replays a test",
  async (timing) => {
    const changed = { ...opsTarget, etag: '"8"' };
    let stale = false;
    await show({
      permissions: testers,
      route: opsRoute,
      respond: (path) => {
        if (path === targets && stale) return reply(200, { items: [changed], next_cursor: null });
        if (path === targets + "/" + opsTarget.id && stale) return reply(200, changed);
        if (
          (path === preview && timing === "before preview" && stale) ||
          (path === send && timing === "during test")
        ) {
          stale = true;
          return reply(412, problem(412));
        }
        return undefined;
      },
    });
    await move();
    await expect.element(output()).toBeVisible();
    stale = timing === "before preview";
    await page.getByLabelText("Destination").selectOptions(opsTarget.id);
    if (timing !== "before preview") {
      await expect.element(sendButton()).toBeEnabled();
      stale = timing === "before test";
      await sendButton().click();
    }
    await expect.element(page.getByRole("alert")).toMatchTextContent("Choose a Destination again");
    await expect.element(output()).not.toBeInTheDocument();
    await expect.element(sendButton()).not.toBeInTheDocument();
    await expect.element(save()).toBeEnabled();
    expect(writes()).toHaveLength(timing === "during test" ? 1 : 0);
    expect(calls.filter((call) => call.path === preview).at(-1)?.body).toMatchObject({
      destination_id: opsTarget.id,
      destination_etag: opsTarget.etag,
    });
  },
);

test.each(["save", "test"])(
  "a second session changed the default before %s, with both ETags unchanged",
  async (action) => {
    let current = operations.id;
    const route = { ...opsRoute, message_profile: { profile_id: null } };
    await show({ permissions: testers, route, defaultId: () => current });
    await move();
    await page.getByLabelText("Destination").selectOptions(opsTarget.id);
    await expect.element(sendButton()).toBeEnabled();
    current = detailed.id;
    await (action === "save" ? save() : sendButton()).click();
    await expect.element(page.getByRole("alert")).toMatchTextContent("Your draft is still here");
    await expect.element(tree().getByRole("listitem").nth(2)).toMatchTextContent("Common Labels");
    await expect.element(save()).toBeDisabled();
    expect(calls.filter(({ path }) => path === catalogue).length).toBeGreaterThanOrEqual(3);
    expect(writes()).toEqual([]);
  },
);

test.each([409, 412])(
  "refused Route PUT %i retains local order without replay or implicit confirmation",
  async (status) => {
    await show({
      route: opsRoute,
      permissions: [...readers, "routes:write"],
      respond: (_path, method) =>
        method === "PUT"
          ? reply(
              status,
              problem(status, status === 409 ? { code: "profile_impact_required" } : {}),
            )
          : undefined,
    });
    await move();
    await save().click();
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent(status === 409 ? "Nothing was saved" : "Your draft is still here");
    await expect.element(save()).toBeDisabled();
    await expect.element(tree().getByRole("listitem").nth(2)).toMatchTextContent("Common Labels");
    expect(writes()).toHaveLength(1);
    expect(writes()[0]).toMatchObject({
      path: routeUrl,
      match: opsRoute.etag,
      body: {
        message_profile: {
          route_override: {
            ...opsRoute.message_profile?.route_override,
            order: [groupLabels, commonLabels, alerts],
          },
        },
      },
    });
  },
);

test("an unsupported preview stops new requests and keeps the current order available", async () => {
  await show({
    permissions: testers,
    respond: (path) => (path === preview ? reply(501, problem(501)) : undefined),
  });
  await expect
    .element(page.getByRole("alert"))
    .toMatchTextContent("Message profiles are unavailable");
  await tree().getByRole("button", { name: "Common Labels" }).click();
  await expect.element(page.getByTestId("block-properties")).toMatchTextContent(commonLabels);
  await expect.element(save()).toBeDisabled();
  await expect.element(sendButton()).not.toBeInTheDocument();
  expect(calls.filter(({ path }) => path === preview)).toHaveLength(1);
  expect(writes()).toEqual([]);
});

const previewSource = () => page.getByLabelText("Preview source", { exact: true });

test.each(["delayed", "retried"])(
  "a %s restoration keeps a newer Destination and Timeline entry",
  async (kind) => {
    const permissions: Permission[] = [...testers, "alert-groups:read", "alerts:read"];
    const group = alertGroup();
    const entry = { id: "TE000000000011", event: "alerts_added", at: "2026-12-01T12:00:00Z" };
    const second = { ...opsTarget, id: "DS0000000000BB", name: "Second target" };
    const storage = "muster.editor.test." + opsRoute.id;
    sessionStorage.setItem(
      storage,
      JSON.stringify({ actor: PETR.id, editor: testKey(), session: opened.id }),
    );
    let finish!: (response: Response) => void;
    const waiting = new Promise<Response>((done) => {
      finish = done;
    });
    let reads = 0;
    try {
      const { client } = await show({
        permissions,
        route: opsRoute,
        respond: (path) => {
          if (path === targets)
            return reply(200, { items: [opsTarget, second], next_cursor: null });
          if (path === targets + "/" + second.id) return reply(200, second);
          if (path === "/api/v1/alert-groups")
            return reply(200, { items: [group], next_cursor: null });
          if (path.endsWith("/timeline")) return reply(200, { items: [entry], next_cursor: null });
          if (path === "/api/v1/message-test-sessions/" + opened.id) {
            reads++;
            if (reads === 2) return kind === "retried" ? reply(503, problem(503)) : waiting;
            return reply(200, published);
          }
          return undefined;
        },
      });
      client.setQueryData(getGetMeQueryKey(), { ...tester, permissions });
      const panel = page.getByTestId("editor-tests");
      const proceed = panel.getByRole("button", { name: "Continue", exact: true });
      const refresh = panel.getByRole("button", { name: "Check session" });
      await proceed.click();
      await expect.poll(() => reads).toBe(2);
      const picker = page.getByLabelText("Destination", { exact: true });
      await picker.selectOptions(second.id);
      await page.getByLabelText("Alert Group", { exact: true }).selectOptions(group.id);
      await page.getByLabelText("Message", { exact: true }).selectOptions("thread");
      const timeline = page.getByLabelText("Timeline entry");
      await timeline.selectOptions(entry.id);
      if (kind === "retried") {
        await refresh.click();
        await proceed.click();
      } else finish(reply(200, published));
      await expect
        .element(panel)
        .toMatchTextContent("Preview the current draft with this Destination");
      await expect.element(panel).toMatchTextContent(checked.chat_id);
      await expect.element(picker).toHaveValue(second.id);
      await expect.element(timeline).toHaveValue(entry.id);
      const update = panel.getByRole("button", { name: "Update Root message" });
      await page.getByLabelText("Message", { exact: true }).selectOptions("root");
      await expect.poll(latest).toMatchObject({ destination_id: second.id });
      await expect.element(update).not.toBeInTheDocument();
      await picker.selectOptions(opsTarget.id);
      await expect.element(update).toBeEnabled();
      expect(writes()).toEqual([]);
    } finally {
      sessionStorage.removeItem(storage);
    }
  },
);

test("opening an editor session takes just the current successful interactive preview", async () => {
  const target = "/api/v1/message-test-targets/preview";
  const sessions = "/api/v1/message-test-sessions";
  const { client } = await show({
    permissions: testers,
    respond: (path) => {
      if (path === target) return reply(200, checked);
      if (path === sessions) return reply(201, opened);
      if (path === sessions + "/" + opened.id) return reply(200, opened);
      return undefined;
    },
  });
  client.setQueryData(getGetMeQueryKey(), { ...tester, permissions: testers });
  const check = page.getByRole("button", { name: "Check test address" });
  await move();
  await page.getByLabelText("Destination").selectOptions(opsTarget.id);
  await expect.element(sendButton()).toBeEnabled();
  await expect.element(check).toBeEnabled();
  await previewSource().selectOptions("alertmanager");
  await page.getByLabelText("Alertmanager JSON", { exact: true }).fill('{"alerts":[');
  await expect.element(check).not.toBeInTheDocument();
  await previewSource().selectOptions("mixed_statuses");
  await page.getByLabelText("Thread event").selectOptions("reminder");
  await expect.poll(latest).toMatchObject({
    destination_id: opsTarget.id,
    destination_etag: opsTarget.etag,
    source: { example: "mixed_statuses" },
    simulation: { event: "reminder" },
  });
  await expect.element(sendButton()).not.toBeInTheDocument();
  await check.click();
  await page.getByRole("button", { name: "Open test session" }).click();
  await expect.element(page.getByRole("button", { name: "Check session" })).toBeVisible();
  expect(writes().map((entry) => entry.path)).toEqual([target, sessions]);
  expect(writes()[1]?.body).toMatchObject({ draft: latest(), confirmation: checked.confirmation });
  await expect.element(page.getByText("Unsaved changes")).toBeVisible();
  await page.getByRole("button", { name: "Start new", exact: true }).click();
  await expect.element(check).toBeVisible();
});

test("simulation keeps the edited document and target but cannot send the original C-38 sample", async () => {
  await show({ permissions: testers });
  await move();
  await page.getByLabelText("Destination").selectOptions(opsTarget.id);
  await expect.element(sendButton()).toBeEnabled();
  const original = latest();
  await previewSource().selectOptions("mixed_statuses");
  await page.getByLabelText("Alert Group status").selectOptions("snoozed");
  await page.getByLabelText("Thread event").selectOptions("reminder");
  await expect.poll(latest).toMatchObject({
    destination_id: opsTarget.id,
    source: { example: "mixed_statuses" },
    simulation: { status: "snoozed", event: "reminder" },
  });
  await expect.element(output()).toBeVisible();
  await expect.element(sendButton()).not.toBeInTheDocument();
  await previewSource().selectOptions("alertmanager");
  const input = page.getByLabelText("Alertmanager JSON", { exact: true });
  await input.fill('{"alerts":[');
  await expect.element(input).toHaveAttribute("aria-invalid", "true");
  await expect.element(output()).not.toBeInTheDocument();
  await expect.element(sendButton()).not.toBeInTheDocument();
  await expect
    .element(page.getByTestId("preview-controls").getByRole("alert"))
    .toMatchTextContent("/source/alertmanager");
  await previewSource().selectOptions("single_alert");
  await expect.poll(latest).toMatchObject({ source: { example: "single_alert" } });
  await previewSource().selectOptions("alertmanager");
  await expect.element(input).toHaveValue('{"alerts":[');
  await previewSource().selectOptions("original");
  await expect.element(sendButton()).toBeEnabled();
  expect(latest()).toEqual(original);
  await expect.element(page.getByText("Unsaved changes")).toBeVisible();
  expect(writes()).toEqual([]);
});

test("an expired source from another Route drops the result and preserves the unsaved input", async () => {
  const group = alertGroup({ route: { id: "RT000000000012", name: "Source A" } });
  const removed = alertGroup({ id: "AG000000000089", details_removed: true });
  let expired = false;
  await show({
    route: opsRoute,
    permissions: [...testers, "alert-groups:read", "alerts:read"],
    respond: (path) => {
      if (path === "/api/v1/alert-groups")
        return reply(200, { items: [group, removed], next_cursor: null });
      if (path === preview && expired)
        return reply(
          422,
          problem(422, {
            errors: [{ pointer: "/source/alert_group_id", code: "unknown_id" }],
          }),
        );
      return undefined;
    },
  });
  await move();
  await previewSource().selectOptions("alert_group");
  const pick = page.getByLabelText("Alert Group", { exact: true });
  await pick.selectOptions(group.id);
  expect(pick.element().querySelector(`option[value="${removed.id}"]`)).toBeNull();
  await expect.poll(latest).toMatchObject({
    route_id: opsRoute.id,
    source: { alert_group_id: group.id },
  });
  expect(latest()).not.toHaveProperty("alert_group_id");
  await expect.element(output()).toBeVisible();
  expired = true;
  await page.getByLabelText("Alert Group status").selectOptions("resolved");
  await expect.element(page.getByText("/source/alert_group_id")).toBeVisible();
  await expect.element(output()).not.toBeInTheDocument();
  await expect.element(pick).toHaveValue(group.id);
  await expect.element(pick).toHaveAttribute("aria-invalid", "true");
  await expect.element(page.getByText("Unsaved changes")).toBeVisible();
  expect(writes()).toEqual([]);
});

test("loss of Alert access removes real data and an actor switch clears the pasted JSON", async () => {
  const group = alertGroup();
  const { client } = await show({
    permissions: [...testers, "alert-groups:read", "alerts:read"],
    respond: (path) =>
      path === "/api/v1/alert-groups"
        ? reply(200, { items: [group], next_cursor: null })
        : undefined,
  });
  await previewSource().selectOptions("alert_group");
  await page.getByLabelText("Alert Group", { exact: true }).selectOptions(group.id);
  await expect.element(output()).toBeVisible();
  seedSession(client, PETR, "admin", [...testers, "alert-groups:read"]);
  await expect.element(output()).not.toBeInTheDocument();
  await expect.element(page.getByLabelText("Alert Group", { exact: true })).not.toBeInTheDocument();
  await previewSource().selectOptions("alertmanager");
  const input = page.getByLabelText("Alertmanager JSON", { exact: true });
  await input.fill("private input");
  seedSession(client, SERGEY, "admin", testers);
  await expect.element(previewSource()).toHaveValue("original");
  await previewSource().selectOptions("alertmanager");
  await expect.element(input).toHaveValue("");
  await expect.element(output()).not.toBeInTheDocument();
  expect(writes()).toEqual([]);
});

test.each(["user", "permission", "invalid input"])(
  "the current export disappears on a change of %s",
  async (change) => {
    const result = profilePreview();
    result.state = {
      status: "firing",
      language: "en",
      started_at: "2026-10-12T09:00:00Z",
      firing_count: 1,
      resolved_count: 0,
    };
    result.technical = { assumed_limits: false, payload: { message: "Private example" } };
    const { client } = await show({
      permissions: testers,
      respond: (path) =>
        path === preview && JSON.stringify(latest()).includes("single_alert")
          ? reply(200, result)
          : undefined,
    });
    await previewSource().selectOptions("single_alert");
    await page.getByTestId("show-payload").click();
    await expect.element(page.getByTestId("technical-text")).toMatchTextContent("Private example");
    const download = page.getByTestId("download-payload");
    await expect.element(download).toBeEnabled();
    const previous = download.element();
    const url = vi.spyOn(URL, "createObjectURL");
    if (change === "user") seedSession(client, SERGEY, "admin", testers);
    else if (change === "permission") seedSession(client, PETR, "admin", editors);
    else await previewSource().selectOptions("alertmanager");
    await expect.element(download).not.toBeInTheDocument();
    await expect.element(page.getByTestId("copy-payload")).not.toBeInTheDocument();
    await expect.element(page.getByText(/Private example/)).not.toBeInTheDocument();
    previous.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    expect(url).not.toHaveBeenCalled();
    expect(writes()).toEqual([]);
  },
);

test("a Destination preview requires all reads, an explicit Route and no send permission", async () => {
  const permissions: Permission[] = [...readers, "destinations:read", "templates:preview"];
  const { client } = await show({
    destination: true,
    route: opsRoute,
    permissions: permissions.filter((p) => p !== "routes:read"),
  });
  const panel = page.getByTestId("destination-profile-preview");
  await expect.element(panel).not.toBeInTheDocument();
  seedSession(client, PETR, "admin", permissions);
  await expect.element(panel).toBeVisible();
  expect(calls).toEqual([]);
  await page.getByLabelText("Preview on Route").selectOptions(opsRoute.id);
  await expect.element(output()).toBeVisible();
  expect(latest()).toMatchObject({
    source: { example: "single_alert" },
    profile_id: operations.id,
    destination_id: opsTarget.id,
    route_id: opsRoute.id,
    route_override: opsRoute.message_profile?.route_override,
  });
  expect(calls.some((call) => call.path === catalogue)).toBe(false);
  await page.getByLabelText("Preview mode").selectOptions("profile");
  await expect.poll(latest).not.toHaveProperty("route_id");
  expect(latest()).not.toHaveProperty("route_override");
  await expect.element(sendButton()).not.toBeInTheDocument();
  seedSession(client, PETR, "admin", readers);
  await expect.element(panel).not.toBeInTheDocument();
  expect(writes()).toEqual([]);
});

test("an earlier actor's pending real sample cannot enter the new session", async () => {
  const group = alertGroup();
  const late = delayedReply();
  const permissions: Permission[] = [...testers, "alert-groups:read", "alerts:read"];
  let waiting = true;
  const { client } = await show({
    permissions,
    respond: (path) => {
      if (path === "/api/v1/alert-groups") return reply(200, { items: [group], next_cursor: null });
      if (path === preview && waiting && JSON.stringify(latest()).includes(group.id))
        return late.response;
      return undefined;
    },
  });
  await previewSource().selectOptions("alert_group");
  await page.getByLabelText("Alert Group", { exact: true }).selectOptions(group.id);
  await expect.poll(latest).toMatchObject({ source: { alert_group_id: group.id } });
  waiting = false;
  seedSession(client, SERGEY, "admin", permissions);
  await expect.element(previewSource()).toHaveValue("original");
  await expect.element(output()).toMatchTextContent("HighErrorRate");
  late.finish(reply(200, profilePreview("Earlier actor only")));
  await late.response;
  await expect.poll(() => client.isFetching()).toBe(0);
  await expect.element(output()).toMatchTextContent("HighErrorRate");
  await expect.element(page.getByText("Earlier actor only")).not.toBeInTheDocument();
  expect(writes()).toEqual([]);
});

test.each(["common", "channel"])(
  "Profile only keeps additions to the Route %s layer editable by ID",
  async (layer) => {
    await show({ route: opsRoute, permissions: testers });
    await page.getByLabelText("Preview mode").selectOptions("profile");
    await page.getByLabelText("Settings layer").selectOptions(layer);
    await previewSource().selectOptions("single_alert");
    const add = tree().getByLabelText("Add block");
    const block = tree().getByRole("button", { name: "Custom text", exact: true });
    await add.selectOptions("custom_text");
    await expect.element(block).toHaveAttribute("aria-pressed", "true");
    const removed = block.element().getAttribute("data-block");
    await property("Text").fill("Temporary");
    await page.getByRole("button", { name: "Remove block" }).click();
    await expect.element(block).not.toBeInTheDocument();
    await expect.element(save()).toBeDisabled();

    await add.selectOptions("custom_text");
    await expect.element(block).toHaveAttribute("aria-pressed", "true");
    const id = block.element().getAttribute("data-block");
    expect(id).toMatch(/^MB/);
    expect(id).not.toBe(removed);
    await alertsButton().click();
    await block.click();
    await property("Text").fill("Only here");
    await expect.element(page.getByTestId("block-properties")).toMatchTextContent(id ?? "");
    await expect.poll(latest).toMatchObject({ source: { example: "single_alert" } });
    await expect.element(output()).toBeVisible();
    expect(latest()).not.toHaveProperty("route_id");
    expect(latest()).not.toHaveProperty("route_override");
    expect(latest()).not.toHaveProperty("route_channels");
    expect(latest()).toMatchObject({ document: operations.document });
    await expect.element(property("Text")).toHaveValue("Only here");
    await save().click();
    await expect.poll(() => writes().length).toBe(1);
    const local = { blocks: [{ id, kind: "custom_text", settings: { text: "Only here" } }] };
    expect(writes()[0]).toMatchObject({
      path: routeUrl,
      method: "PUT",
      body: {
        message_profile:
          layer === "common"
            ? { route_override: local }
            : { route_channels: { mattermost: local } },
      },
    });
  },
);

test.each([
  { layer: "common", when: "during" },
  { layer: "channel", when: "during" },
  { layer: "common", when: "after" },
  { layer: "channel", when: "after" },
])(
  "Profile only switched $when the Route PUT keeps the $layer field error",
  async ({ layer, when }) => {
    const put = delayedReply();
    await show({
      route: opsRoute,
      permissions: testers,
      respond: (_path, method) => (method === "PUT" ? put.response : undefined),
    });
    const mode = page.getByLabelText("Preview mode");
    const settings = page.getByLabelText("Settings layer");
    const channel = page.getByLabelText("Channel", { exact: true });
    await tree().getByRole("button", { name: "Common Labels" }).click();
    await property("Block caption").fill("Common edit");
    await settings.selectOptions("channel");
    await channel.selectOptions("telegram");
    await property("Block caption").fill("Channel edit");
    await channel.selectOptions("mattermost");
    await alertsButton().click();
    await save().click();
    await expect.poll(() => writes().length).toBe(1);
    expect(writes()[0]?.body).toMatchObject({
      message_profile: {
        route_override: { changes: [{ id: commonLabels, settings: { caption: "Common edit" } }] },
        route_channels: {
          telegram: { changes: [{ id: commonLabels, settings: { caption: "Channel edit" } }] },
        },
      },
    });
    if (when === "during") await mode.selectOptions("profile");
    const path = layer === "common" ? "route_override" : "route_channels/telegram";
    const pointer = "/message_profile/" + path + "/changes/0/settings/caption";
    put.finish(reply(422, problem(422, { errors: [{ pointer, code: "invalid_format" }] })));
    await expect.element(page.getByText(pointer)).toBeVisible();
    if (when === "after") await mode.selectOptions("profile");
    await page.getByRole("button", { name: "Check Common Labels" }).click();
    await expect.element(mode).toHaveValue("profile");
    await expect.element(settings).toHaveValue(layer);
    if (layer === "channel") await expect.element(channel).toHaveValue("telegram");
    const caption = property("Block caption");
    await expect.element(caption).toHaveValue(layer === "common" ? "Common edit" : "Channel edit");
    await expect.element(caption).toHaveAttribute("aria-invalid", "true");
    await expect.element(caption).toHaveFocus();
    await expect.element(save()).toBeDisabled();
    await caption.fill("Corrected");
    await expect.element(save()).toBeEnabled();
    expect(writes()).toHaveLength(1);
  },
);

test.each([
  { owner: "Route", canPreview: true },
  { owner: "Route", canPreview: false },
  { owner: "profile", canPreview: true },
])(
  "a rejected $owner channel Thread template returns to its field with preview permission $canPreview",
  async ({ owner, canPreview }) => {
    // A channel-only Route PUT omits the sole Alerts block. For a profile PUT,
    // the Route chosen for preview overrides the very field being corrected.
    const editingRoute = owner === "Route";
    const blocks = operations.document.blocks.filter((block) => block.id !== alerts);
    const profile = editingRoute ? { ...operations, document: { blocks } } : operations;
    const route = {
      ...opsRoute,
      message_profile: {
        profile_id: profile.id,
        route_override: editingRoute
          ? { blocks: operations.document.blocks.filter((block) => block.id === alerts) }
          : { thread: { template: "Route template" } },
      },
    };
    const pointer = editingRoute
      ? "/message_profile/route_channels/telegram/thread/template"
      : "/document/profile_channels/telegram/thread/template";
    const rejected = "{{ missingFunction }}";
    await show({
      route: editingRoute ? route : undefined,
      profile,
      permissions: canPreview ? testers : editors,
      respond: (path, method) => {
        if (method === "PUT")
          return reply(422, problem(422, { errors: [{ pointer, code: "invalid_format" }] }));
        if (path === routes) return reply(200, { items: [route] });
        if (path === routeUrl) return reply(200, route);
        if (path === preview && editingRoute) return reply(200, profilePreview("Profile", blocks));
        return undefined;
      },
    });
    if (canPreview) {
      if (editingRoute) await page.getByLabelText("Preview mode").selectOptions("profile");
      else await page.getByLabelText("Preview on Route").selectOptions(route.id);
      await expect.element(output()).toBeVisible();
      if (editingRoute) expect(latest()).not.toHaveProperty("route_override");
      else expect(latest()).toMatchObject({ route_override: route.message_profile.route_override });
    }
    const layer = page.getByLabelText("Settings layer");
    const channel = page.getByLabelText("Channel", { exact: true });
    const message = page.getByLabelText("Message", { exact: true });
    const template = page.getByTestId("thread-settings").getByLabelText("Alert line template", {
      exact: true,
    });
    await layer.selectOptions("channel");
    await channel.selectOptions("telegram");
    await message.selectOptions("thread");
    await expect.element(template).toHaveValue("Pod {{ .Alert.Labels.pod }}");
    await template.fill(rejected);
    await save().click();
    await expect.element(page.getByText(pointer)).toBeVisible();
    const telegram = { thread: { template: rejected } };
    expect(writes()[0]).toMatchObject({
      method: "PUT",
      path: editingRoute ? routeUrl : profileUrl,
      body: editingRoute
        ? { message_profile: { route_channels: { telegram } } }
        : { document: { profile_channels: { telegram } } },
    });
    expect(writes()[0]?.body).not.toHaveProperty("message_profile.route_override");
    await expect.element(template).toHaveAttribute("aria-invalid", "true");
    await expect.element(save()).toBeDisabled();
    await channel.selectOptions("mattermost");
    await expect.element(template).toHaveAttribute("aria-invalid", "false");
    await layer.selectOptions("common");
    await message.selectOptions("root");
    await alertsButton().click();
    await expect.element(property("Alert line template")).toHaveAttribute("aria-invalid", "false");
    await expect.element(save()).toBeDisabled();
    await page.getByRole("button", { name: "Check Thread" }).click();
    await expect.element(layer).toHaveValue("channel");
    await expect.element(channel).toHaveValue("telegram");
    await expect.element(message).toHaveValue("thread");
    await expect.element(template).toHaveValue(rejected);
    await expect.element(template).toHaveFocus();
    await expect.element(template).toHaveAttribute("aria-invalid", "true");
    await expect.element(save()).toBeDisabled();
    await template.fill("{{ .Alert.Labels.pod }}");
    await expect.element(template).toHaveAttribute("aria-invalid", "false");
    await expect.element(save()).toBeEnabled();
    expect(writes()).toHaveLength(1);
    expect(calls.some((call) => call.path === preview)).toBe(canPreview);
  },
);

test.each([
  { owner: "Route Thread", canPreview: false },
  { owner: "Route Thread", canPreview: true },
  { owner: "profile Alerts", canPreview: false },
  { owner: "Telegram Thread", canPreview: false },
])(
  "a rejected Telegram Thread format keeps focus with a $owner template and preview permission $canPreview",
  async ({ owner, canPreview }) => {
    const line = '{{ println "first" }}second';
    const base = profileWithLabels();
    const blocks = base.document.blocks.map((block) =>
      block.id === alerts && owner === "profile Alerts"
        ? { ...block, settings: { ...block.settings, template: line } }
        : block,
    );
    const profile = { ...base, document: { blocks } };
    const shared = owner === "Route Thread" ? { format: "d", template: line } : { format: "d" };
    const telegram = owner === "Telegram Thread" ? { template: line } : undefined;
    const route = {
      ...opsRoute,
      message_profile: {
        profile_id: profile.id,
        route_override: { thread: shared },
        ...(telegram && { route_channels: { telegram: { thread: telegram } } }),
      },
    };
    const pointer = "/message_profile/route_channels/telegram/thread/format";
    await show({
      route,
      profile,
      permissions: canPreview ? testers : editors,
      respond: (path, method) => {
        if (method === "PUT")
          return reply(422, problem(422, { errors: [{ pointer, code: "invalid_format" }] }));
        if (path === preview) return reply(200, profilePreview("Profile", blocks));
        return undefined;
      },
    });
    if (canPreview) {
      await page.getByLabelText("Preview mode").selectOptions("profile");
      await expect.element(output()).toBeVisible();
    }
    const layer = page.getByLabelText("Settings layer");
    const channel = page.getByLabelText("Channel", { exact: true });
    const message = page.getByLabelText("Message", { exact: true });
    const panel = page.getByTestId("thread-settings");
    const format = panel.getByLabelText("Alert format", { exact: true });
    const template = panel.getByLabelText("Alert line template", { exact: true });
    await layer.selectOptions("channel");
    await channel.selectOptions("telegram");
    await message.selectOptions("thread");
    await expect.element(template).toHaveValue(line);
    await expect.element(format).toHaveValue("d");
    await format.selectOptions("b");
    await save().click();
    await expect.element(page.getByText(pointer)).toBeVisible();
    const { name, group_key, matchers, policy } = route;
    expect(writes()[0]?.body).toEqual({
      name,
      group_key,
      matchers,
      policy,
      message_profile: { route_channels: { telegram: { thread: { ...telegram, format: "b" } } } },
    });
    await expect.element(format).toHaveAttribute("aria-invalid", "true");
    await expect.element(template).toHaveAttribute("aria-invalid", "false");
    await channel.selectOptions("mattermost");
    await layer.selectOptions("common");
    await expect.element(format).toHaveAttribute("aria-invalid", "false");
    await expect.element(template).toHaveAttribute("aria-invalid", "false");
    await message.selectOptions("root");
    await page.getByRole("button", { name: "Check Thread" }).click();
    await expect.element(layer).toHaveValue("channel");
    await expect.element(channel).toHaveValue("telegram");
    await expect.element(message).toHaveValue("thread");
    await expect.element(format).toHaveValue("b");
    await expect.element(format).toHaveAttribute("aria-invalid", "true");
    await expect.element(format).toHaveFocus();
    await expect.element(template).toHaveValue(line);
    await expect.element(template).toHaveAttribute("aria-invalid", "false");
    await expect.element(save()).toBeDisabled();
    await format.selectOptions("d");
    await expect.element(format).toHaveAttribute("aria-invalid", "false");
    await expect.element(save()).toBeEnabled();
    expect(writes()).toHaveLength(1);
    expect(calls.some((call) => call.path === preview)).toBe(canPreview);
  },
);

const privateBody = {
  groupKey: "preview",
  status: "firing",
  alerts: [
    { status: "firing", labels: { alertname: "PrivateExample" }, startsAt: "2026-12-21T09:00:00Z" },
  ],
};
const privateInput = JSON.stringify(privateBody);
const destinationRoute = () => page.getByLabelText("Preview on Route");
const destinationMode = () => page.getByLabelText("Preview mode");
const pasted = () => page.getByLabelText("Alertmanager JSON", { exact: true });
const eventPicker = () => page.getByLabelText("Thread event");
const previewCalls = () => calls.filter((call) => call.path === preview).length;

async function enterDestinationPreview(mode: string) {
  await destinationRoute().selectOptions(opsRoute.id);
  await destinationMode().selectOptions(mode);
  await previewSource().selectOptions("alertmanager");
  await pasted().fill(privateInput);
  await eventPicker().selectOptions("reminder");
  await expect.poll(latest).toMatchObject({
    destination_id: opsTarget.id,
    source: { alertmanager: privateBody },
    simulation: { event: "reminder" },
  });
  await expect.element(output()).toBeVisible();
}

test.each(["route", "profile"])(
  "a live Route unlink stops a pending Destination preview in %s mode and keeps its input",
  async (mode) => {
    const late = delayedReply();
    let pending = false;
    let current = opsRoute;
    const { client } = await show({
      destination: true,
      route: opsRoute,
      permissions: testers,
      respond: (path) => {
        if (path === routeUrl) return reply(200, current);
        if (pending && path === preview) return late.response;
        return undefined;
      },
    });
    await enterDestinationPreview(mode);
    pending = true;
    await page.getByLabelText("Alert Group status").selectOptions("acknowledged");
    await expect.poll(latest).toMatchObject({ simulation: { status: "acknowledged" } });
    const before = previewCalls();
    current = { ...opsRoute, etag: '"2"', destinations: [], destination_ids: [] };
    applyHint(client, { type: "route", id: opsRoute.id });
    await expect.element(page.getByRole("alert")).toMatchTextContent("no longer sends here");
    pending = false;
    late.finish(reply(200, profilePreview("Detached response")));
    await late.response;
    await expect.poll(() => client.isFetching()).toBe(0);
    await expect.element(output()).not.toBeInTheDocument();
    await expect.element(page.getByText("Detached response")).not.toBeInTheDocument();
    expect(previewCalls()).toBe(before);
    current = { ...opsRoute, etag: '"3"' };
    applyHint(client, { type: "route", id: opsRoute.id });
    await expect.element(output()).toMatchTextContent("HighErrorRate");
    await expect.element(destinationMode()).toHaveValue(mode);
    await expect.element(pasted()).toHaveValue(privateInput);
    await expect.element(eventPicker()).toHaveValue("reminder");
    await expect.element(page.getByLabelText("Alert Group status")).toHaveValue("acknowledged");
    expect(previewCalls()).toBe(before + 1);
    if (mode === "route") expect(latest()).toMatchObject({ route_etag: '"3"' });
    else expect(latest()).not.toHaveProperty("route_id");
    expect(writes()).toEqual([]);
  },
);

test("a transient Destination read failure pauses preview and preserves the same user's choices", async () => {
  const target = mattermostDestination({ routes: [{ id: opsRoute.id, name: opsRoute.name }] });
  let failed = false;
  const { client } = await show({
    destination: "live",
    route: opsRoute,
    permissions: testers,
    respond: (path) =>
      path === targets + "/" + target.id
        ? failed
          ? reply(503, problem(503))
          : reply(200, target)
        : undefined,
  });
  await enterDestinationPreview("profile");
  const before = previewCalls();
  failed = true;
  applyHint(client, { type: "destination", id: target.id });
  await expect.element(page.getByRole("alert")).toBeVisible();
  await expect.element(output()).not.toBeInTheDocument();
  await expect.element(destinationRoute()).toHaveValue(opsRoute.id);
  const reads = calls.length;
  applyHint(client, { type: "route", id: opsRoute.id });
  await expect.poll(() => client.isFetching()).toBe(0);
  expect(calls).toHaveLength(reads);
  expect(previewCalls()).toBe(before);
  failed = false;
  applyHint(client, { type: "destination", id: target.id });
  await expect.element(output()).toBeVisible();
  await expect.element(destinationRoute()).toHaveValue(opsRoute.id);
  await expect.element(destinationMode()).toHaveValue("profile");
  await expect.element(pasted()).toHaveValue(privateInput);
  await expect.element(eventPicker()).toHaveValue("reminder");
  expect(latest()).not.toHaveProperty("route_id");
  expect(previewCalls()).toBe(before + 1);
  expect(writes()).toEqual([]);
});

test.each(["actor", "permission", "refusal"])(
  "a Destination preview clears private inputs on a change of %s",
  async (change) => {
    const target = mattermostDestination({ routes: [{ id: opsRoute.id, name: opsRoute.name }] });
    let refused = false;
    const { client } = await show({
      destination: "live",
      route: opsRoute,
      permissions: testers,
      respond: (path) =>
        path === targets + "/" + target.id
          ? refused
            ? reply(403, problem(403))
            : reply(200, target)
          : undefined,
    });
    await enterDestinationPreview("profile");
    const before = previewCalls();
    if (change === "actor") {
      seedSession(client, SERGEY, "admin", testers);
    } else if (change === "permission") {
      seedSession(client, PETR, "admin", readers);
      await expect.element(destinationRoute()).not.toBeInTheDocument();
      seedSession(client, PETR, "admin", testers);
    } else {
      refused = true;
      applyHint(client, { type: "destination", id: target.id });
      await expect.element(destinationRoute()).not.toBeInTheDocument();
      refused = false;
      applyHint(client, { type: "destination", id: target.id });
    }
    await expect.element(destinationRoute()).toHaveValue("");
    await expect.element(output()).not.toBeInTheDocument();
    expect(previewCalls()).toBe(before);
    await destinationRoute().selectOptions(opsRoute.id);
    await expect.element(destinationMode()).toHaveValue("route");
    await expect.element(previewSource()).toHaveValue("single_alert");
    await previewSource().selectOptions("alertmanager");
    await expect.element(pasted()).toHaveValue("");
    await expect.element(eventPicker()).toHaveValue("");
    expect(writes()).toEqual([]);
  },
);

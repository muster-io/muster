// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { MessageProfile, Permission, Route } from "../api/gen/model";
import i18n from "../i18n";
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
import { PETR, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- panel visibility and pointer interaction depend on CSS
import "../styles.css";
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

beforeEach(async () => {
  await page.viewport(1280, 800);
  await i18n.changeLanguage("en");
  calls.length = 0;
});

afterEach(() => {
  vi.restoreAllMocks();
});

interface Options {
  route?: Route;
  profile?: MessageProfile;
  permissions?: Permission[];
  ready?: boolean | null;
  defaultId?: () => string;
  respond?: (path: string, method: string) => Response | undefined;
}

async function show({
  route,
  profile = operations,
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
      component: () =>
        route ? (
          <MessageProfileEditor route={route} />
        ) : (
          <MessageProfileEditor profileId={profile.id} />
        ),
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return client;
}

async function move() {
  await tree().getByRole("button", { name: "Common Labels" }).click();
  await tree().getByRole("button", { name: "Move up" }).click();
  await expect.element(page.getByText("Unsaved changes")).toBeVisible();
}

test.each([false, null])(
  "ready=%s blocks all profile requests even on a direct link",
  async (ready) => {
    await show({ ready, permissions: testers });
    await expect.element(page.getByText(/Message profiles are unavailable/)).toBeVisible();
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
  await expect.element(sendButton()).not.toBeInTheDocument();
  expect(calls.some(({ path }) => path.includes("alert-groups"))).toBe(false);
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

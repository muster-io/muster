// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { Permission, ProfileImpact } from "../api/gen/model";
import i18n from "../i18n";
import { defaults, detailed, operations } from "../test/fixtures/message-profiles";
import { PETR, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- position the dialog above Base UI's inert backdrop
import "../styles.css";
import { MessageProfileImpact } from "./message-profile-impact";

const change = { action: "delete_profile", profile_id: operations.id } as const;
const profiles = "/api/v1/message-profiles";
const changes = "/api/v1/message-profile-changes";
const permissions: Permission[] = [
  "message-profiles:read",
  "message-profiles:write",
  "routes:read",
  "routes:write",
];
const confirm = () => page.getByRole("button", { name: "Confirm changes" });
const open = () => page.getByRole("button", { name: "Open" }).click();
const analysis = (n: number): ProfileImpact => ({
  target_id: operations.id,
  action: change.action,
  etag: '"' + n + '"',
  organization_id: "RG000000000001",
  organization_etag: '"8"',
  default_profile_id: detailed.id,
  new_default_profile_id: detailed.id,
  default_required: false,
  complete: true,
  confirmation: "proposal" + n,
  applied: false,
  teams: [],
  routes: [],
  profiles: [
    {
      id: operations.id,
      etag: '"' + n + '"',
      content_revision: 1,
      owning_team_id: null,
      new_owning_team_id: null,
      deleted: true,
    },
  ],
});

function Harness() {
  const [visible, setVisible] = useState(false);
  const close = () => setVisible(false);
  return (
    <>
      <button type="button" onClick={() => setVisible(true)}>
        Open
      </button>
      {visible && <MessageProfileImpact change={change} close={close} onApplied={close} />}
    </>
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(() => {
  onlineManager.setOnline(true);
  vi.restoreAllMocks();
});

async function show(
  options: { status?: number; preview?: (n: number) => Response | Promise<Response> } = {},
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(client, PETR, "admin", permissions);
  client.setQueryData(getGetMeQueryKey(), { message_profiles_ready: true });
  const previews: unknown[] = [];
  const commits: { body: unknown; etag: string | null }[] = [];
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const path = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      location.origin,
    ).pathname;
    if (path === profiles)
      return Promise.resolve(
        reply(200, { ...defaults, items: [operations, detailed], next_cursor: null }),
      );
    if (path === "/api/v1/routes") return Promise.resolve(reply(200, { items: [] }));
    const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : null;
    if (path === changes + "/preview") {
      previews.push(body);
      return Promise.resolve(
        options.preview?.(previews.length) ?? reply(200, analysis(previews.length)),
      );
    }
    if (path === changes) {
      commits.push({ body, etag: new Headers(init?.headers).get("If-Match") });
      if (commits.length === 1 && options.status)
        return Promise.resolve(reply(options.status, problem(options.status)));
      return Promise.resolve(
        reply(200, { ...analysis(previews.length), applied: true, confirmation: undefined }),
      );
    }
    return Promise.resolve(reply(403, problem(403)));
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <Harness />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  await open();
  return { previews, commits, client };
}

test.each([409, 412])(
  "a %i needs another analysis and a second explicit confirmation",
  async (status) => {
    const { previews, commits } = await show({ status });
    await expect.element(confirm()).toBeEnabled();
    await confirm().click();
    await expect.element(page.getByRole("alert")).toMatchTextContent("Review changes again");
    await expect.element(confirm()).toBeEnabled();
    expect(previews).toEqual([change, change]);
    expect(commits).toEqual([{ body: { change, confirmation: "proposal1" }, etag: '"1"' }]);
    await confirm().click();
    await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
    expect(commits).toEqual(
      [1, 2].map((n) => ({ body: { change, confirmation: "proposal" + n }, etag: '"' + n + '"' })),
    );
  },
);

test("a late complete analysis after Escape cannot authorize a new incomplete proposal", async () => {
  let finishFirst!: (response: Response) => void;
  const first = new Promise<Response>((resolve) => {
    finishFirst = resolve;
  });
  const { previews, commits } = await show({
    preview: (n) => (n === 1 ? first : reply(200, { ...analysis(n), complete: false })),
  });
  await expect.poll(() => previews.length).toBe(1);
  await userEvent.keyboard("{Escape}");
  await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
  await open();
  await expect.poll(() => previews.length).toBe(2);
  finishFirst(reply(200, analysis(1)));
  await expect.element(page.getByText("Deleted", { exact: false })).toBeVisible();
  await expect.element(confirm()).toBeDisabled();
  expect(commits).toEqual([]);
});

test("a complete response without a confirmation cannot be applied", async () => {
  const { commits } = await show({
    preview: (n) => reply(200, { ...analysis(n), confirmation: undefined }),
  });
  await expect.element(page.getByTestId("impact-analysis")).toBeVisible();
  await expect.element(confirm()).toBeDisabled();
  expect(commits).toEqual([]);
});

test("losing write permission withdraws the analysis and confirmation", async () => {
  const { client, commits } = await show();
  await expect.element(confirm()).toBeEnabled();
  seedSession(client, PETR, "admin", ["message-profiles:read"]);
  await expect.element(page.getByRole("alert")).toMatchTextContent("permission");
  await expect.element(page.getByTestId("impact-analysis")).not.toBeInTheDocument();
  await expect.element(confirm()).toBeDisabled();
  expect(commits).toEqual([]);
});

test("offline confirmation is never queued for reconnect", async () => {
  const { commits } = await show();
  await expect.element(confirm()).toBeEnabled();
  onlineManager.setOnline(false);
  await confirm().click();
  await expect.element(page.getByRole("alert")).toMatchTextContent("offline");
  await userEvent.keyboard("{Escape}");
  await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
  onlineManager.setOnline(true);
  await open();
  await expect.element(confirm()).toBeEnabled();
  expect(commits).toEqual([]);
});

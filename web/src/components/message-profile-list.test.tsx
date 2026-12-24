// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Use the generated client with a two-page catalogue. Session permissions
// and the optional readiness flag on Me are deliberately independent.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { Permission } from "../api/gen/model";
import i18n from "../i18n";
import { defaults, detailed, managed } from "../test/fixtures/message-profiles";
import { PETR, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- position the dialog above Base UI's inert backdrop
import "../styles.css";
import { MessageProfileList } from "./message-profile-list";

const button = (name: string) => page.getByRole("button", { name, exact: true });
const calls: string[] = [];
const profiles = "/api/v1/message-profiles";
const read: Permission = "message-profiles:read";

beforeEach(async () => {
  calls.length = 0;
  await i18n.changeLanguage("en");
});
afterEach(() => {
  vi.restoreAllMocks();
});

async function show(
  permissions: Permission[],
  readiness: boolean | undefined,
  unavailable = false,
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(client, PETR, "admin", permissions);
  client.setQueryData(
    getGetMeQueryKey(),
    readiness === undefined ? {} : { message_profiles_ready: readiness },
  );
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      location.origin,
    );
    calls.push(`${init?.method ?? "GET"} ${url.pathname}${url.search}`);
    if (url.pathname === profiles) {
      if (unavailable) return Promise.resolve(reply(501, problem(501)));
      const next = url.searchParams.get("cursor") === "second";
      return Promise.resolve(
        reply(200, {
          ...defaults,
          items: [next ? managed : detailed],
          next_cursor: next ? null : "second",
        }),
      );
    }
    if (url.pathname === profiles + "/" + detailed.id) return Promise.resolve(reply(200, detailed));
    if (url.pathname === profiles + "/" + managed.id) {
      return Promise.resolve(
        init?.method === "PUT" ? reply(412, problem(412)) : reply(200, managed),
      );
    }
    if (url.pathname === "/api/v1/routes")
      return Promise.resolve(
        reply(200, {
          items: [
            { name: "Default", message_profile: { profile_id: null } },
            { name: "Billing", message_profile: { profile_id: managed.id } },
          ],
        }),
      );
    if (url.pathname === "/api/v1/teams")
      return Promise.resolve(
        reply(200, {
          items: [{ id: managed.owning_team_id, name: "Finance" }],
          next_cursor: null,
        }),
      );
    return Promise.resolve(reply(403, problem(403)));
  });
  const router = createRouter({
    routeTree: createRootRoute({ component: MessageProfileList }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

describe("Message profile catalogue", () => {
  test.each([undefined, false])(
    "no requests from a direct visit with readiness %s",
    async (ready) => {
      await show([read, "message-profiles:write", "teams:read", "routes:read"], ready);
      await expect.element(page.getByText(/Message profiles are unavailable/)).toBeVisible();
      expect(calls).toEqual([]);
    },
  );

  test("a write permission alone cannot open the catalogue", async () => {
    await show(["message-profiles:write", "organization:write"], true);
    await expect.element(page.getByRole("heading", { name: "No access" })).toBeVisible();
    expect(calls).toEqual([]);
  });

  test("a 501 stops at the first read, with no supporting requests", async () => {
    await show([read, "message-profiles:write", "teams:read", "routes:read"], true, true);
    await expect.element(page.getByText(/Message profiles are unavailable/)).toBeVisible();
    expect(calls).toHaveLength(1);
    expect(button("Create profile").elements()).toHaveLength(0);
  });

  test("only profile read and Organization write allow inspection, without an Organization, Route or Team read", async () => {
    await show([read, "organization:write"], true);
    await expect.element(button("Payments")).toBeVisible();
    await userEvent.click(button("Detailed"));
    await expect.element(page.getByText("Group Labels", { exact: true })).toBeVisible();
    await expect.element(page.getByText("Common Labels", { exact: true })).toBeVisible();
    expect(calls).toHaveLength(3);
    expect(calls[1]).toContain("cursor=second");
    expect(calls.every((call) => call.startsWith("GET " + profiles))).toBe(true);
    for (const name of ["Create profile", "Copy", "Rename", "Save", "Delete"]) {
      expect(button(name).elements()).toHaveLength(0);
    }
  });

  test("profile write without Organization write can rename a managed copy, retaining a refused name", async () => {
    await show([read, "message-profiles:write", "routes:read", "teams:read"], true);
    await expect.element(page.getByText("Team Finance")).toBeVisible();
    await userEvent.click(button("Detailed"));
    await expect.element(page.getByText("Inherited by Default")).toBeVisible();
    await expect.element(button("Copy")).toBeVisible();
    expect(button("Rename").elements()).toHaveLength(0);
    await userEvent.click(button("Payments"));
    await expect.element(page.getByText("Chosen on Billing")).toBeVisible();
    await userEvent.click(button("Rename"));
    const dialog = page.getByRole("dialog", { name: "Rename Payments" });
    await expect.element(dialog.getByRole("note")).toBeVisible();
    const input = dialog.getByLabelText("Profile name");
    const save = dialog.getByRole("button", { name: "Save", exact: true });
    await userEvent.fill(input, "Keep this");
    await userEvent.click(save);
    await expect
      .element(dialog.getByRole("alert"))
      .toHaveTextContent(
        "This Message profile has changed. Keep a copy of your edits and reload before trying again.",
      );
    await expect.element(input).toHaveValue("Keep this");
    await expect.element(save).toBeDisabled();
    expect(calls.filter((c) => c.startsWith("PUT "))).toHaveLength(1);
  });
});

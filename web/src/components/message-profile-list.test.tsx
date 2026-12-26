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

import {
  getGetMessageProfileQueryKey,
  getListMessageProfilesQueryKey,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import { getListTeamsQueryKey } from "../api/gen/endpoints/teams/teams";
import type { Permission, ProfileImpact } from "../api/gen/model";
import i18n from "../i18n";
import { applyHint } from "../lib/live";
import { defaults, detailed, managed, operations } from "../test/fixtures/message-profiles";
import { PETR, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- position the dialog above Base UI's inert backdrop
import "../styles.css";
import { MessageProfileList } from "./message-profile-list";

const button = (name: string) => page.getByRole("button", { name, exact: true });
const calls: string[] = [];
const profiles = "/api/v1/message-profiles";
const payments = profiles + "/" + managed.id;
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
  handle?: (url: URL, init: RequestInit) => Response | Promise<Response> | undefined,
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
    const custom = handle?.(url, init ?? {});
    if (custom) return Promise.resolve(custom);
    if (url.pathname === profiles) {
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
    if (url.pathname === payments) {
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
    history: createMemoryHistory({ initialEntries: ["/message-profiles"] }),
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

const primary = { ...operations, name: "Primary", etag: '"4"' };

async function renameDefault(handle: (url: URL, init: RequestInit) => Response | undefined) {
  let current = operations;
  const client = await show(
    [read, "message-profiles:write", "organization:read", "organization:write"],
    true,
    (url, init) => {
      const response = handle(url, init);
      if (response) return response;
      if (url.pathname === profiles)
        return reply(200, {
          ...defaults,
          default_message_profile_id: current.id,
          items: [current, detailed],
          next_cursor: null,
        });
      if (url.pathname === profiles + "/" + current.id) {
        if (init.method === "PUT") current = primary;
        return reply(200, current);
      }
      return undefined;
    },
  );
  await button(operations.name).click();
  await button("Rename").click();
  await page.getByLabelText("Profile name").fill(primary.name);
  await button("Save").click();
  await expect.element(button(primary.name)).toHaveAttribute("aria-expanded", "true");
  await expect.element(page.getByText("Saved Primary.")).toBeVisible();
  return client;
}

describe("Message profile catalogue", () => {
  test("a refreshed catalogue clears the saved default after deletion even if the Organization read fails", async () => {
    const changes = "/api/v1/message-profile-changes";
    const organization = "/api/v1/organization";
    let deleted = false;
    const proposals: unknown[] = [];
    await renameDefault((url, init) => {
      if (url.pathname === profiles && deleted)
        return reply(200, { ...defaults, items: [detailed], next_cursor: null });
      if (url.pathname === organization) return reply(503, problem(503));
      if (url.pathname === changes + "/preview")
        proposals.push(typeof init.body === "string" ? JSON.parse(init.body) : null);
      else if (url.pathname === changes) deleted = true;
      else return undefined;
      const complete = proposals.length === 2;
      const impact: ProfileImpact = {
        action: "delete_profile",
        target_id: primary.id,
        etag: primary.etag,
        organization_id: "RG000000000001",
        organization_etag: '"8"',
        default_profile_id: primary.id,
        new_default_profile_id: complete ? detailed.id : null,
        default_required: !complete,
        complete,
        applied: deleted,
        confirmation: complete && !deleted ? "approved" : undefined,
        routes: [],
        teams: [],
        profiles: [
          {
            id: primary.id,
            etag: primary.etag,
            content_revision: primary.content_revision,
            owning_team_id: null,
            new_owning_team_id: null,
            deleted: true,
          },
        ],
      };
      return reply(200, impact);
    });
    await button("Delete profile").click();
    await page.getByLabelText("Replacement Organization default").selectOptions(detailed.id);
    await expect.element(button("Confirm changes")).toBeEnabled();
    const change = { action: "delete_profile", profile_id: primary.id };
    expect(proposals).toEqual([change, { ...change, default_profile_id: detailed.id }]);
    const before = calls.length;
    await button("Confirm changes").click();
    await expect.element(button(primary.name)).not.toBeInTheDocument();
    await expect.element(button(detailed.name)).toBeVisible();
    await expect.element(page.getByText("Saved Primary.")).not.toBeInTheDocument();
    expect(calls.slice(before)).toEqual([
      "POST " + changes,
      "GET " + organization,
      "GET " + profiles + "?limit=500",
    ]);
  });

  test.each([
    { ...primary, name: "Renamed" },
    { ...primary, id: managed.id },
  ])("a catalogue refresh with $name at $id cannot reuse the saved notice", async (replacement) => {
    let changed = false;
    const client = await renameDefault((url) =>
      changed && url.pathname === profiles
        ? reply(200, { ...defaults, items: [replacement, detailed], next_cursor: null })
        : undefined,
    );
    changed = true;
    const before = calls.length;
    await client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
    await expect.element(button(replacement.name)).toBeVisible();
    await expect.element(page.getByText(/^Saved /)).not.toBeInTheDocument();
    expect(calls.slice(before)).toEqual(["GET " + profiles + "?limit=500"]);
  });

  test.each([undefined, false])(
    "no requests from a direct visit with readiness %s",
    async (ready) => {
      await show([read, "message-profiles:write", "teams:read", "routes:read"], ready);
      await expect.element(page.getByText(/Message profiles are unavailable/)).toBeVisible();
      await expect.element(page.getByTestId("docs-link")).not.toBeInTheDocument();
      expect(calls).toEqual([]);
    },
  );

  test.each(["organization:write", "message-profiles:write"] as const)(
    "%s alone cannot open the catalogue",
    async (permission) => {
      await show([permission], true);
      await expect.element(page.getByRole("heading", { name: "No access" })).toBeVisible();
      await expect.element(page.getByTestId("docs-link")).not.toBeInTheDocument();
      expect(calls).toEqual([]);
    },
  );

  test("a 501 stops supporting reads and automatic refresh until an explicit reload", async () => {
    let unavailable = true;
    const client = await show(
      [read, "message-profiles:write", "teams:read", "routes:read"],
      true,
      (url) => (unavailable && url.pathname === profiles ? reply(501, problem(501)) : undefined),
    );
    await expect.element(page.getByText(/Message profiles are unavailable/)).toBeVisible();
    unavailable = false;
    applyHint(client, { type: "organization", id: null });
    client.getQueryCache().onFocus();
    await client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
    expect(calls).toHaveLength(1);
    expect(button("Create profile").elements()).toHaveLength(0);
    await userEvent.click(button("Reload"));
    await expect.element(button("Payments")).toBeVisible();
    await expect.element(button("Create profile")).toBeVisible();
  });

  test("only profile read and Organization write allow inspection, without an Organization, Route or Team read", async () => {
    await show([read, "organization:write"], true);
    await expect.element(button("Payments")).toBeVisible();
    const title = page.getByTestId("page-title");
    await expect
      .element(title.getByRole("heading", { level: 1 }))
      .toHaveTextContent("Message profiles");
    await expect
      .element(title.getByRole("link", { name: "Guide: Message profiles (opens in a new tab)" }))
      .toHaveAttribute("data-docs", "page.message_profiles");
    await userEvent.click(button("Detailed"));
    await expect.element(page.getByText("Group Labels", { exact: true })).toBeVisible();
    await expect.element(page.getByText("Common Labels", { exact: true })).toBeVisible();
    await expect
      .element(page.getByRole("link", { name: "Open profile" }))
      .toHaveAttribute("href", "/message-profiles/" + detailed.id);
    expect(calls).toHaveLength(3);
    expect(calls[1]).toContain("cursor=second");
    expect(calls.every((call) => call.startsWith("GET " + profiles))).toBe(true);
    for (const name of ["Create profile", "Copy", "Rename", "Save", "Delete"]) {
      expect(button(name).elements()).toHaveLength(0);
    }
  });

  test("keeps a refused name through background errors until read access is lost", async () => {
    let offline = false;
    const client = await show(
      [read, "message-profiles:write", "routes:read", "teams:read"],
      true,
      (url) =>
        offline && (url.pathname === profiles || url.pathname === payments)
          ? reply(503, problem(503))
          : undefined,
    );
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
    offline = true;
    await client.invalidateQueries({ queryKey: getGetMessageProfileQueryKey(managed.id) });
    await client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
    await vi.waitFor(() =>
      expect(document.body.textContent?.match(/Something went wrong\. Try again\./g)).toHaveLength(
        2,
      ),
    );
    await expect.element(input).toHaveValue("Keep this");
    await expect.element(save).toBeDisabled();
    expect(calls.filter((c) => c.startsWith("PUT "))).toHaveLength(1);
    seedSession(client, PETR, "admin", ["message-profiles:write"]);
    await expect.element(page.getByRole("heading", { name: "No access" })).toBeVisible();
    await expect.element(dialog).not.toBeInTheDocument();
    await expect.element(page.getByTestId("docs-link")).not.toBeInTheDocument();
  });

  test.each([
    { rules: "all", allowed: true },
    { rules: ["KR0000000000AA"], allowed: false },
  ])("Copy and Rename without link-rules:read for rules $rules", async ({ rules, allowed }) => {
    const links = { id: "MB000000000005", kind: "links", settings: { rules } };
    const profile = { ...managed, document: { blocks: [...managed.document.blocks, links] } };
    const client = await show([read, "message-profiles:write"], true, (url) =>
      url.pathname === payments ? reply(200, profile) : undefined,
    );
    await userEvent.click(button("Payments"));
    await expect.element(page.getByText("Message blocks", { exact: true })).toBeVisible();
    for (const name of ["Copy", "Rename"]) {
      expect(button(name).elements()).toHaveLength(allowed ? 1 : 0);
    }
    seedSession(client, PETR, "admin", [read, "message-profiles:write", "link-rules:read"]);
    await expect.element(button("Copy")).toBeVisible();
    await expect.element(button("Rename")).toBeVisible();
  });

  describe.each(["Create profile", "Copy"])("%s owner", (action) => {
    test.each(["503", "removed", "revoked", "no permission"])(
      "posts only the visible choice after a Team read with %s",
      async (scenario) => {
        const permissions: Permission[] = [read, "message-profiles:write"];
        const product = { id: "TM000000000002", name: "Product" };
        const posts: unknown[] = [];
        let refresh = false;
        const client = await show(
          scenario === "no permission" ? permissions : [...permissions, "teams:read"],
          true,
          (url, init) => {
            if (refresh && url.pathname === "/api/v1/teams") {
              return scenario === "503"
                ? reply(503, problem(503))
                : reply(200, { items: [product], next_cursor: null });
            }
            if (url.pathname === profiles && init.method === "POST") {
              posts.push(typeof init.body === "string" ? JSON.parse(init.body) : null);
              return reply(201, {
                ...detailed,
                id: "MP000000000003",
                name: "Operations",
                system_key: null,
              });
            }
            return undefined;
          },
        );
        if (action === "Copy") await userEvent.click(button("Detailed"));
        await userEvent.click(button(action));
        const dialog = page.getByRole("dialog");
        const owner = dialog.getByRole("combobox", { name: "Owner" });
        const input = dialog.getByLabelText("Profile name");
        const save = dialog.getByRole("button", { name: "Save", exact: true });
        if (scenario !== "no permission") {
          await expect.element(dialog.getByRole("option", { name: "Finance" })).toBeInTheDocument();
          owner.element().focus();
          await owner.selectOptions("TM000000000001");
          await expect.element(owner).toHaveDisplayValue("Finance");
        }
        await userEvent.fill(input, "Operations");
        await expect.element(input).toHaveFocus();
        if (scenario === "no permission") {
          expect(owner.elements()).toHaveLength(0);
          expect(calls.some((call) => call.includes("/api/v1/teams"))).toBe(false);
        } else {
          if (scenario === "revoked") {
            seedSession(client, PETR, "admin", permissions);
          } else {
            refresh = true;
            await client.invalidateQueries({ queryKey: getListTeamsQueryKey() });
          }
          if (scenario === "503") {
            await vi.waitFor(() =>
              expect(document.body.textContent).toContain("Could not refresh the list of Teams."),
            );
            await expect.element(owner).toHaveDisplayValue("Finance");
          } else {
            await expect.element(owner).toHaveDisplayValue("Selected Team unavailable");
            await expect.element(owner).toHaveAttribute("aria-invalid", "true");
            await expect
              .element(owner)
              .toHaveAccessibleDescription(
                "A Team profile can be used only on Routes owned by that Team. Choose another owner before saving.",
              );
            expect(dialog.getByRole("option", { name: "Finance" }).elements()).toHaveLength(0);
            await expect.element(save).toBeDisabled();
            await userEvent.keyboard("{Enter}");
            expect(posts).toEqual([]);
            await owner.selectOptions(scenario === "removed" ? product.id : "");
            await expect
              .element(owner)
              .toHaveDisplayValue(scenario === "removed" ? "Product" : "Organization");
          }
        }
        await expect.element(save).toBeEnabled();
        await userEvent.click(save);
        await expect.element(dialog).not.toBeInTheDocument();
        const expected =
          scenario === "503" ? managed.owning_team_id : scenario === "removed" ? product.id : null;
        expect(posts).toEqual([
          {
            name: "Operations",
            ...(expected ? { owning_team_id: expected } : {}),
            ...(action === "Copy"
              ? { source_id: detailed.id, source_etag: detailed.etag }
              : {
                  document: {
                    blocks: [{ id: expect.stringMatching(/^MB/), kind: "heading", settings: {} }],
                  },
                }),
          },
        ]);
      },
    );
  });

  test("a pending rename cannot be dismissed and a late read cannot replace the new ETag", async () => {
    let finishRead!: (value: Response) => void;
    let finishSave!: (value: Response) => void;
    let finishCopy!: (value: Response) => void;
    const oldRead = new Promise<Response>((resolve) => {
      finishRead = resolve;
    });
    const pending = new Promise<Response>((resolve) => {
      finishSave = resolve;
    });
    const copying = new Promise<Response>((resolve) => {
      finishCopy = resolve;
    });
    const late: RequestInit[] = [];
    const versions: (string | null)[] = [];
    const copies: unknown[] = [];
    let delay = false;
    await show([read, "message-profiles:write"], true, (url, init) => {
      if (url.pathname === payments && init.method === "PUT") {
        versions.push(new Headers(init.headers).get("If-Match"));
        return pending;
      }
      if (url.pathname === payments && delay) {
        late.push(init);
        return oldRead;
      }
      if (url.pathname === profiles && init.method === "POST") {
        copies.push(typeof init.body === "string" ? JSON.parse(init.body) : null);
        return copying;
      }
      return undefined;
    });
    await userEvent.click(button("Payments"));
    await expect.element(button("Rename")).toBeVisible();
    await userEvent.click(button("Payments"));
    delay = true;
    await userEvent.click(button("Payments"));
    await expect.poll(() => late.length).toBe(1);
    await userEvent.click(button("Rename"));
    const dialog = page.getByRole("dialog");
    const input = dialog.getByLabelText("Profile name");
    await userEvent.fill(input, "Renamed");
    await userEvent.click(button("Save"));
    await expect.element(button("Cancel")).toBeDisabled();
    await expect.element(button("Save")).toBeDisabled();
    await expect.element(input).toBeDisabled();
    expect(button("Close").elements()).toHaveLength(0);
    await userEvent.keyboard("{Escape}");
    await expect.element(input).toHaveValue("Renamed");
    expect(versions).toEqual([managed.etag]);
    const saved = { ...managed, name: "Renamed", etag: '"4"' };
    finishSave(reply(200, saved));
    await expect.element(dialog).not.toBeInTheDocument();
    expect(late[0]?.signal?.aborted).toBe(true);
    finishRead(reply(200, managed));
    await userEvent.click(button("Copy"));
    await userEvent.fill(input, "Another");
    await userEvent.click(button("Save"));
    await expect.element(button("Cancel")).toBeDisabled();
    await userEvent.keyboard("{Escape}");
    await expect.element(input).toHaveValue("Another");
    finishCopy(reply(412, problem(412)));
    await expect.element(dialog.getByRole("alert")).toBeVisible();
    await expect.element(button("Save")).toBeDisabled();
    expect(copies).toEqual([{ name: "Another", source_id: saved.id, source_etag: saved.etag }]);
  });
});

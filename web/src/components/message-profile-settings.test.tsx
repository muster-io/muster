// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Exercise the real Alert handling page with independent Permissions and two
// projections of the same Organization version on either side of activation.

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

import { getListMessageProfilesQueryKey } from "../api/gen/endpoints/message-profiles/message-profiles";
import { getGetOrganizationQueryKey } from "../api/gen/endpoints/organization/organization";
import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { Permission } from "../api/gen/model";
import i18n from "../i18n";
import { Route as AlertHandling } from "../routes/admin.organization.alert-handling";
import { layoutRoute } from "../test/fixtures/message-layout";
import { defaults, detailed, managed, styles } from "../test/fixtures/message-profiles";
import { newRulesApi, organizationOf } from "../test/fixtures/notification-rules";
import { PETR, problem, reply, seedSession } from "../test/fixtures/schedules";
// oxlint-disable-next-line import/no-unassigned-import -- position the dialog above Base UI's inert backdrop
import "../styles.css";

const write: Permission = "organization:write";
const read: Permission = "message-profiles:read";
const label = () => page.getByRole("textbox", { name: "Instance labels, entry 1", exact: true });
const choice = () => page.getByRole("combobox", { name: "Default Message profile" });
const save = () => page.getByRole("button", { name: "Save", exact: true });
const other = { ...managed, owning_team_id: null };
const fallback = layoutRoute({
  id: "RT000000000001",
  name: "Default",
  matchers: [],
  is_default: true,
  message_profile: { profile_id: null },
});

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(() => {
  vi.restoreAllMocks();
});

async function show(permissions: Permission[], ready = true) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(client, PETR, "admin", permissions);
  client.setQueryData(getGetMeQueryKey(), { message_profiles_ready: ready });
  const initial = organizationOf(newRulesApi());
  const puts: unknown[] = [];
  const versions: (string | null)[] = [];
  const changes: unknown[] = [];
  const server = {
    organization: ready ? { ...initial, ...defaults } : initial,
    catalogueStatus: 200,
    reads: 0,
    puts,
    versions,
    changes,
  };
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      location.origin,
    );
    if (url.pathname === "/api/v1/route-profiles")
      return Promise.resolve(
        permissions.includes("routes:read")
          ? reply(200, { items: [{ id: "paging", policy: fallback.policy }] })
          : reply(403, problem(403)),
      );
    if (url.pathname === "/api/v1/routes")
      return Promise.resolve(
        permissions.includes("routes:read")
          ? reply(200, { items: [fallback] })
          : reply(403, problem(403)),
      );
    if (url.pathname === "/api/v1/message-profiles") {
      server.reads++;
      const status = server.catalogueStatus;
      return Promise.resolve(
        reply(
          status,
          status === 200
            ? { ...defaults, items: [detailed, other], next_cursor: null }
            : problem(status),
        ),
      );
    }
    if (
      url.pathname.startsWith("/api/v1/message-profile-changes") &&
      typeof init?.body === "string"
    ) {
      const apply = !url.pathname.endsWith("/preview");
      changes.push(JSON.parse(init.body));
      if (!permissions.includes("routes:read")) return Promise.resolve(reply(403, problem(403)));
      if (apply) {
        versions.push(new Headers(init.headers).get("If-Match"));
        server.organization = {
          ...server.organization,
          ...defaults,
          default_message_profile_id: other.id,
          etag: '"2"',
        };
      }
      return Promise.resolve(
        reply(200, {
          target_id: initial.id,
          organization_id: initial.id,
          action: "change_default",
          etag: initial.etag,
          organization_etag: initial.etag,
          default_profile_id: detailed.id,
          new_default_profile_id: other.id,
          profiles: [],
          teams: [],
          routes: [
            {
              id: fallback.id,
              etag: fallback.etag,
              effect: "follow",
              before: { profile_id: null, effective_profile_id: detailed.id, owning_team_id: null },
              after: { profile_id: null, effective_profile_id: other.id, owning_team_id: null },
            },
          ],
          applied: apply,
          complete: true,
          confirmation: "reviewed",
        }),
      );
    }
    if (url.pathname === "/api/v1/organization") {
      if (init?.method === "PUT" && typeof init.body === "string") {
        const update: unknown = JSON.parse(init.body);
        if (!update || typeof update !== "object") return Promise.resolve(reply(400, problem(400)));
        server.puts.push(update);
        server.versions.push(new Headers(init.headers).get("If-Match"));
        return Promise.resolve(reply(200, { ...server.organization, ...update, etag: '"2"' }));
      }
      return Promise.resolve(reply(200, server.organization));
    }
    return Promise.resolve(reply(403, problem(403)));
  });
  const component = AlertHandling.options.component;
  const router = createRouter({
    routeTree: createRootRoute({ component }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  await expect.element(label()).toHaveValue("pod");
  return { client, server };
}

async function saveLabels(puts: unknown[]) {
  await userEvent.click(save());
  await expect.element(page.getByTestId("alert-handling-status")).toHaveTextContent("Saved.");
  expect(puts).toHaveLength(1);
  expect(puts[0]).toMatchObject({ instance_labels: ["zone"] });
  for (const field of Object.keys(defaults)) expect(puts[0]).not.toHaveProperty(field);
}

describe("Alert handling and Message profiles", () => {
  test("Organization write alone saves Instance labels without profile reads or changes", async () => {
    const { server } = await show([write]);
    expect(choice().elements()).toHaveLength(0);
    await userEvent.fill(label(), "zone");
    await saveLabels(server.puts);
    expect(server.reads).toBe(0);
  });

  test("profile read without profile write can select an Organization default", async () => {
    const { server } = await show([write, read, "routes:read"]);
    await expect.element(choice()).toHaveValue(detailed.id);
    await userEvent.selectOptions(choice(), other.id);
    await userEvent.fill(label(), "zone");
    await userEvent.click(save());
    const confirm = page.getByRole("button", { name: "Confirm changes" });
    await expect
      .element(page.getByTestId("impact-route"))
      .toMatchTextContent("Follow the new default");
    await expect.element(confirm).toBeEnabled();
    await confirm.click();
    await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
    const change = { action: "change_default", default_profile_id: other.id };
    expect(server.changes).toEqual([change, { change, confirmation: "reviewed" }]);
    expect(server.puts).toHaveLength(0);
    await expect.element(label()).toHaveValue("zone");
    await saveLabels(server.puts);
    expect(server.versions).toEqual(['"1"', '"2"']);
  });

  test("the Default route requires route read access even on a clean inheritance change", async () => {
    const { server } = await show([write, read]);
    await userEvent.selectOptions(choice(), other.id);
    await userEvent.fill(label(), "zone");
    await userEvent.click(save());
    await expect
      .element(page.getByRole("dialog").getByRole("alert"))
      .toMatchTextContent("permission");
    await expect.element(page.getByRole("button", { name: "Confirm changes" })).toBeDisabled();
    await userEvent.keyboard("{Escape}");
    await expect.element(choice()).toHaveValue(other.id);
    await expect.element(label()).toHaveValue("zone");
    expect(server.changes).toEqual([]);
    expect(server.puts).toEqual([]);
  });

  test("activation at the same ETag seeds only the newly visible fields", async () => {
    const { client, server } = await show([write, read], false);
    await userEvent.fill(label(), "zone");
    expect(server.reads).toBe(0);
    client.setQueryData(getGetMeQueryKey(), { message_profiles_ready: true });
    server.organization = { ...server.organization, ...defaults };
    await client.invalidateQueries({ queryKey: getGetOrganizationQueryKey() });
    await expect.element(choice()).toHaveValue(detailed.id);
    await expect.element(page.getByLabelText("Emoji for Storm")).toHaveValue(styles.storm.emoji);
    await expect.element(page.getByLabelText("Excluded labels, entry 1")).toHaveValue("cluster");
    await expect.element(label()).toHaveValue("zone");
    await saveLabels(server.puts);
    expect(server.versions).toEqual(['"1"']);
  });

  test("a background 503 preserves an editable palette until access is denied", async () => {
    const { client, server } = await show([write, read]);
    const storm = page.getByLabelText("Emoji for Storm");
    await userEvent.fill(storm, "🌊");
    server.catalogueStatus = 503;
    await client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
    await expect.element(page.getByText("Something went wrong. Try again.")).toBeVisible();
    await expect.element(storm).toHaveValue("🌊");
    await expect.element(save()).toBeEnabled();
    await userEvent.fill(storm, styles.storm.emoji);
    await userEvent.fill(label(), "zone");
    await saveLabels(server.puts);
    server.catalogueStatus = 403;
    await client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
    await expect.element(storm).not.toBeInTheDocument();
  });
});

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The sub-navigation of Organization in a real browser: its entries in order, the Audit log last, each with its
// Permission, the page an address without a sub-entry leads to, and the landmark it is.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, test } from "vitest";
import { render } from "vitest-browser-react";

import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { Permission } from "../api/gen/model";
import i18n from "../i18n";
import {
  ORGANIZATION_NAVIGATION,
  OrganizationNav,
  firstOrganizationPage,
  organizationDocs,
  organizationEntries,
} from "./organization-nav";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

const ADMIN: Permission[] = [
  "organization:write",
  "organization:read",
  "lookup-tables:read",
  "link-rules:read",
  "message-profiles:read",
  "system-status:read",
  "audit-log:read",
];
const RESPONDER: Permission[] = [
  "alert-groups:read",
  "lookup-tables:read",
  "link-rules:read",
  "message-profiles:read",
];

async function renderNav(permissions: Permission[], ready = true) {
  const client = new QueryClient();
  client.setQueryData(getGetMeQueryKey(), { message_profiles_ready: ready });
  const rootRoute = createRootRoute({
    component: () => <OrganizationNav permissions={permissions} />,
  });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/admin/organization/keyring"] }),
  });
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

describe("organization navigation", () => {
  test("lists the thirteen entries in order, each with its Permission", () => {
    expect(ORGANIZATION_NAVIGATION.map((e) => [e.to, e.permission])).toEqual([
      ["/admin/organization/general", "organization:write"],
      ["/admin/organization/severity-levels", "organization:write"],
      ["/admin/organization/alert-handling", "organization:write"],
      ["/admin/organization/security", "organization:write"],
      ["/admin/organization/outbound", "organization:read"],
      ["/admin/organization/retention", "organization:write"],
      ["/admin/organization/keyring", "organization:read"],
      ["/admin/organization/outgoing-heartbeat", "organization:write"],
      ["/admin/organization/lookup-tables", "lookup-tables:read"],
      ["/admin/organization/link-rules", "link-rules:read"],
      ["/message-profiles", "message-profiles:read"],
      ["/admin/system-status", "system-status:read"],
      ["/admin/audit-log", "audit-log:read"],
    ]);
  });

  test("an Admin sees every entry in a landmark named Organization", async () => {
    const screen = await renderNav(ADMIN);
    const nav = screen.getByRole("navigation", { name: "Organization" });
    await expect.element(nav).toBeVisible();
    const names = nav
      .getByRole("link")
      .elements()
      .map((e) => e.textContent);
    expect(names).toEqual([
      "General",
      "Severity levels",
      "Alert handling",
      "Security",
      "Outbound addresses",
      "Retention",
      "Keyring",
      "Outgoing heartbeat",
      "Lookup tables",
      "Link rules",
      "Message profiles",
      "System status",
      "Audit log",
    ]);
    await expect
      .element(nav.getByRole("link", { name: "Keyring" }))
      .toHaveAttribute("data-status", "active");
    await expect
      .element(nav.getByRole("link", { name: "System status" }))
      .toHaveAttribute("href", "/admin/system-status");
    await expect
      .element(nav.getByRole("link", { name: "Audit log" }))
      .toHaveAttribute("href", "/admin/audit-log");
  });

  test("the catalogue and an individual profile share a guide separate from Alert handling", () => {
    expect(organizationDocs("/message-profiles")).toBe("page.message_profiles");
    expect(organizationDocs("/message-profiles/MP000000000001")).toBe("page.message_profiles");
    expect(organizationDocs("/admin/organization/alert-handling")).toBe(
      "page.organization.alert_handling",
    );
  });

  test("a Responder sees Lookup tables, Link rules and Message profiles after activation", async () => {
    expect(organizationEntries(RESPONDER).map((e) => e.label)).toEqual([
      "lookupTables",
      "linkRules",
      "messageProfiles",
    ]);
    const screen = await renderNav(RESPONDER);
    const nav = screen.getByRole("navigation", { name: "Organization" });
    await expect.element(nav.getByRole("link", { name: "Lookup tables" })).toBeVisible();
    await expect
      .element(nav.getByRole("link", { name: "Message profiles" }))
      .toHaveAttribute("href", "/message-profiles");
    expect(nav.getByRole("link").elements()).toHaveLength(3);
  });

  test("hides the catalogue before activation even with the read Permission", async () => {
    const screen = await renderNav(ADMIN, false);
    await expect.element(screen.getByRole("link", { name: "Link rules" })).toBeVisible();
    await expect
      .element(screen.getByRole("link", { name: "Message profiles" }))
      .not.toBeInTheDocument();
  });

  test("a session that can open no entry gets no sub-navigation", async () => {
    const screen = await renderNav(["alert-groups:read"]);
    await expect.element(screen.getByRole("navigation")).not.toBeInTheDocument();
  });

  test("the address of Organization leads to the first entry the session can open", () => {
    expect(firstOrganizationPage(ADMIN)).toBe("/admin/organization/general");
    expect(firstOrganizationPage(RESPONDER)).toBe("/admin/organization/lookup-tables");
    expect(firstOrganizationPage(["system-status:read"])).toBe("/admin/system-status");
    expect(firstOrganizationPage(["audit-log:read"])).toBe("/admin/audit-log");
    expect(firstOrganizationPage(["alert-groups:read"])).toBeUndefined();
  });
});

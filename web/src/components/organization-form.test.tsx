// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The update an Organization page sends (C-33.FR-11): everything as read, except the mark, which is left out so that
// the API keeps it, and the other read-only fields. And a page that takes up the version its own rules editor saved
// (C-41.FR-9): with no unsaved edits its form never shows "Someone else changed these settings", not even for one
// render, and saves at the new version; with unsaved edits the conflict stays.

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

import { getGetOrganizationResponseMock } from "../api/gen/endpoints/organization/organization.faker";
import { useGetOrganization } from "../api/gen/endpoints/organization/organization";
import type { Organization } from "../api/gen/model";
import i18n from "../i18n";
import { defaults } from "../test/fixtures/message-profiles";
import { type RulesApi, installRulesApi, newRulesApi } from "../test/fixtures/notification-rules";
import { PETR, hasText, seedSession } from "../test/fixtures/schedules";
import { DefaultNotificationRules } from "./default-notification-rules";
import { SaveBar, organizationInput, useOrganizationForm } from "./organization-form";

describe("organizationInput", () => {
  test("only sends presentation settings a page explicitly changes", () => {
    const org = { ...getGetOrganizationResponseMock(), ...defaults };
    const input = organizationInput(org, { message_label_exclusions: [] });
    expect(input).not.toHaveProperty("default_message_profile_id");
    expect(input).not.toHaveProperty("message_status_styles");
    expect(input.message_label_exclusions).toEqual([]);
  });

  test("leaves the mark out of the update of a marked Organization", () => {
    const marked = { ...getGetOrganizationResponseMock(), managed_by: "terraform" };
    const input = organizationInput(marked);
    expect("managed_by" in input).toBe(false);
    expect(input.name).toBe(marked.name);
  });

  test("leaves it out of the update of an unmarked one, and keeps the patch", () => {
    const unmarked = { ...getGetOrganizationResponseMock(), managed_by: null };
    const input = organizationInput(unmarked, { name: "Other" });
    expect("managed_by" in input).toBe(false);
    expect(input.name).toBe("Other");
  });
});

const STALE = "Someone else changed these settings. Reload to see them.";
let api: RulesApi;
let staleSeen: boolean[] = [];

/** A page as Organization → Alert handling builds it: a form of the settings, and the rules with their own save. */
function Form({ organization }: { organization: Organization }) {
  const { form, formRef, onSubmit, state, adopt } = useOrganizationForm<{ name: string }>({
    organization,
    values: (org) => ({ name: org.name }),
    patch: (v) => ({ name: v.name }),
    fields: () => ["name"],
  });
  staleSeen.push(state.stale);
  return (
    <>
      <form ref={formRef} noValidate onSubmit={onSubmit}>
        <input aria-label="Name" {...form.register("name")} />
        <SaveBar state={state} testId="form-status" />
      </form>
      <DefaultNotificationRules
        organization={organization}
        onSaved={(saved) => {
          if (!state.dirty) {
            adopt(saved);
          }
        }}
      />
    </>
  );
}

function Page() {
  const query = useGetOrganization();
  return query.data === undefined ? null : <Form organization={query.data} />;
}

async function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "admin", ["organization:write", "connections:read"]);
  const root = createRootRoute({ component: Page });
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const button = (name: string) => page.getByRole("button", { name, exact: true });
const orgPuts = () =>
  api.calls.filter((c) => c.method === "PUT" && c.url === "/api/v1/organization");

async function saveRules() {
  await userEvent.click(button("Edit sequences"));
  const normal = page.getByTestId("editor-normal");
  await userEvent.click(normal.getByRole("button", { name: "Add action", exact: true }));
  const editor = page.getByTestId("notification-rules-editor");
  await userEvent.click(editor.getByRole("button", { name: "Save", exact: true }));
  await expect.element(editor).not.toBeInTheDocument();
}

describe("a page that saves its rules on their own", () => {
  beforeEach(async () => {
    api = newRulesApi();
    staleSeen = [];
    await i18n.changeLanguage("en");
    installRulesApi(api);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  test("with no unsaved edits takes up the saved version: no conflict for any render, and the form saves at it", async () => {
    await renderPage();
    await expect.element(button("Edit sequences")).toBeVisible();
    await saveRules();
    await expect.poll(() => api.organizationVersion).toBe(2);
    // The query of the Organization shows the saved version too: the rules in words follow it.
    await hasText(
      page.getByTestId("default-rule-normal"),
      "Normal: 2 Mentions in the Thread at the same time.",
    );
    expect(staleSeen.length).toBeGreaterThan(0);
    expect(staleSeen).not.toContain(true);
    expect(page.getByText(STALE).elements()).toHaveLength(0);
    await userEvent.fill(page.getByLabelText("Name"), "Renamed");
    await userEvent.click(button("Save"));
    await hasText(page.getByTestId("form-status"), "Saved.");
    expect(orgPuts().map((c) => c.ifMatch)).toEqual(['"1"', '"2"']);
    expect(staleSeen).not.toContain(true);
  });

  test("with unsaved edits keeps the conflict, which is real", async () => {
    await renderPage();
    await userEvent.fill(page.getByLabelText("Name"), "Unsaved");
    await saveRules();
    await expect.element(page.getByText(STALE)).toBeVisible();
  });
});

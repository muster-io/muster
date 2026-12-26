// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The message layout editor page in a real browser, against a stubbed API (C-38.FR-2, FR-5, FR-9, FR-15, C-38.AC-10):
// the header and the hint; "Apply to the Route" sends the layout with the Route's ETag in If-Match and shows the
// Route's own layout with nothing unsaved; "Labels in the message" sit in place under Key labels and save through
// `own_message_labels` without turning Muster's default into a layout of the Route's own; "Up to {N} values" refuses 0
// and 21 at the field before a save and shows the server's `out_of_range` and `too_long` at their fields; "Reset to
// default" sends `own_message_layout` false and shows Muster's default read back, keeping the labels; a refused save
// (412) offers "Reload the Route", which drops the draft; leaving with unsaved changes asks first; on a Route with a
// Root message template the blocks it renders say so, link to its editor and "Remove the template" goes in the same
// save as the layout; a User without routes:write reads the same blocks — in English and Russian. Beside the blocks,
// "Preview on real Alert Groups" renders the draft before it is saved, with the Route's template unless the draft
// removes it, and says so without templates:preview; every text of the preview and the test message exists in
// English and Russian (C-38.FR-12, AC-10).

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type {
  Permission,
  Route,
  RouteInput,
  Session,
  TemplatePreviewRequest,
} from "../api/gen/model";
import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { draftOf } from "../lib/message-layout";
import en from "../locales/en.json";
import ru from "../locales/ru.json";
import { MessageLayoutPage } from "../routes/routes.$routeId_.message-layout";
import {
  LAYOUT_ROUTE_ID,
  layoutRoute,
  previewResult,
  routeMessageLayout,
} from "../test/fixtures/message-layout";
import { hasText } from "../test/fixtures/schedules";
import { applyInput } from "./message-layout-editor";

interface Problem {
  status: number;
  errors?: { pointer: string; code: string }[];
}

interface Server {
  route: Route;
  /** The answer to the next PUT, instead of saving it. */
  refuse: Problem | null;
  puts: { ifMatch: string | null; body: RouteInput }[];
  /** The previews the page asked for. */
  previews: TemplatePreviewRequest[];
}

let server: Server;

function reply(status: number, body: unknown): Promise<Response> {
  return Promise.resolve(
    new Response(JSON.stringify(body), {
      status,
      headers: { "Content-Type": status >= 400 ? "application/problem+json" : "application/json" },
    }),
  );
}

/** The Route as the stubbed server stores the input: the layout, the labels and the template. */
function saved(route: Route, input: RouteInput): Route {
  const own = input.own_message_layout ?? route.own_message_layout;
  const ownLabels = input.own_message_labels ?? route.own_message_labels;
  return {
    ...route,
    policy: input.policy,
    own_message_layout: own,
    message_layout: own ? (input.message_layout ?? route.message_layout) : routeMessageLayout(),
    own_message_labels: ownLabels,
    message_labels: ownLabels
      ? (input.message_labels ?? route.message_labels)
      : ["system", "team", "namespace"],
    etag: `"${Number(route.etag.replaceAll('"', "")) + 1}"`,
  };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  server = { route: layoutRoute(), refuse: null, puts: [], previews: [] };
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const method = init?.method ?? "GET";
    if (url === `/api/v1/routes/${LAYOUT_ROUTE_ID}`) {
      if (method === "PUT") {
        const raw = init?.body;
        // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the body the page sent
        const body = JSON.parse(typeof raw === "string" ? raw : "{}") as RouteInput;
        server.puts.push({ ifMatch: new Headers(init?.headers).get("if-match"), body });
        if (server.refuse !== null) {
          const { status, errors } = server.refuse;
          server.refuse = null;
          return reply(status, { type: "about:blank", title: "refused", status, errors });
        }
        server.route = saved(server.route, body);
        return reply(200, server.route);
      }
      return reply(200, server.route);
    }
    if (url === `/api/v1/routes/${LAYOUT_ROUTE_ID}/label-suggestions`) {
      return reply(200, {
        items: [
          { label: "cluster", example_value: "prod", alert_group_count: 3 },
          { label: "pod", example_value: "checkout-api-7d9f4", alert_group_count: 2 },
        ],
      });
    }
    if (url === "/api/v1/organization") {
      return reply(200, { retention: { alert_details_days: 90 } });
    }
    if (url === "/api/v1/template-previews") {
      const raw = init?.body;
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the request the page sent
      const body = JSON.parse(typeof raw === "string" ? raw : "{}") as TemplatePreviewRequest;
      server.previews.push(body);
      return reply(200, previewResult("markdown", { sample: "example" }));
    }
    return reply(200, { items: [], next_cursor: null });
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

async function renderPage(permissions: Permission[] = ["routes:read", "routes:write"]) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const read: SessionRead = {
    session: {
      state: "active",
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the page reads only the Permissions
      user: { id: "US0000000000ME", name: "Me", time_zone: "UTC" } as Session["user"],
      csrf_token: "csrf",
      expires_at: "2026-12-01T19:00:00Z",
      idle_expires_at: "2026-12-01T19:00:00Z",
      docs_version: "latest",
      method: "local",
      permissions,
    },
    ended: false,
  };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  queryClient.setQueryData(getGetMeQueryKey(), { message_profiles_ready: true });
  const root = createRootRoute({ component: () => <Outlet /> });
  const editor = createRoute({
    getParentRoute: () => root,
    path: "/",
    component: () => <MessageLayoutPage routeId={LAYOUT_ROUTE_ID} />,
  });
  const routePage = createRoute({
    getParentRoute: () => root,
    path: "/routes/$routeId",
    component: () => <p>The Route</p>,
  });
  const elsewhere = createRoute({
    getParentRoute: () => root,
    path: "/elsewhere",
    component: () => <p>Elsewhere</p>,
  });
  const router = createRouter({
    routeTree: root.addChildren([editor, routePage, elsewhere]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  await expect.element(page.getByTestId("layout-blocks")).toBeVisible();
  return router;
}

const button = (name: string) => page.getByRole("button", { name, exact: true });
const row = (name: string) =>
  page.getByRole("listitem").filter({ has: page.getByRole("heading", { name, exact: true }) });
const chips = () =>
  page
    .getByTestId("layout-field")
    .elements()
    .map((e) => e.getAttribute("data-key"));
const blocks = () =>
  page
    .getByTestId("layout-block")
    .elements()
    .map((e) => e.getAttribute("data-block"));
const alertsInput = () => page.getByTestId("layout-alerts-listed-input");

/** Whether the page asks before it unloads: the browser's beforeunload is cancelled. */
function unload(): boolean {
  const event = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(event);
  return event.defaultPrevented;
}

/** Presses a button from the keyboard. */
async function press(locator: { element: () => Element }) {
  await expect.poll(() => locator.element()).toBeTruthy();
  const el = locator.element();
  if (el instanceof HTMLElement) {
    el.focus();
  }
  await userEvent.keyboard("{Enter}");
}

describe("the page", () => {
  test("shows the header, the hint, the blocks and Muster's default, with nothing to apply", async () => {
    await renderPage();
    await expect
      .element(
        page.getByRole("heading", { name: "Message layout · Route Infrastructure", level: 1 }),
      )
      .toBeVisible();
    await expect
      .element(page.getByTestId("message-layout-hint"))
      .toHaveTextContent("Applies to every Destination of the Route");
    await expect.element(page.getByTestId("layout-source")).toHaveTextContent("Muster's default");
    expect(blocks()).toEqual(["fields", "text", "labels", "alerts"]);
    expect(chips()).toEqual(["severity", "route", "teams", "started"]);
    await expect.element(button("Apply to the Route")).toBeDisabled();
    await expect.element(button("Reset to default")).toBeDisabled();
    await expect.element(page.getByTestId("layout-unsaved")).not.toBeInTheDocument();
    // The preview has its place beside the blocks; without templates:preview it says why it shows nothing.
    await expect.element(page.getByTestId("message-layout-preview-slot")).toBeInTheDocument();
    await expect
      .element(page.getByTestId("message-layout-preview-slot").getByTestId("layout-preview-denied"))
      .toHaveTextContent("The preview needs the Permission to preview templates.");
    await expect.element(alertsInput()).toHaveValue(5);
    await expect
      .element(page.getByRole("spinbutton", { name: "Up to 5 values", exact: true }))
      .toBeVisible();
  });

  test("'Apply to the Route' saves the fields, the order and the switches with the Route's ETag", async () => {
    await renderPage();
    await button("+ field").click();
    await button("Firing / total").click();
    await button("cluster — e.g. prod").click();
    await button("Remove Teams").click();
    const up = row("Alert list").getByRole("button", { name: "Move up", exact: true });
    await up.click();
    await up.click();
    await row("Text").getByRole("switch", { name: "Description" }).click();
    await page.getByRole("switch", { name: "Other links" }).click();
    await expect.element(page.getByTestId("layout-unsaved")).toHaveTextContent("Unsaved changes");
    await button("Apply to the Route").click();

    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    const put = server.puts[0];
    expect(put?.ifMatch).toBe('"1"');
    expect(put?.body).toMatchObject({
      name: "Infrastructure",
      own_message_layout: true,
      message_layout: {
        order: ["fields", "alerts", "text", "labels"],
        fields: [
          { field: "severity" },
          { field: "route" },
          { field: "started" },
          { field: "firing_total" },
          { field: "label", label: "cluster" },
        ],
        show_summary: true,
        show_description: false,
        show_labels: true,
        show_alerts: true,
        alerts_listed: 5,
        show_links: false,
      },
    });
    // The labels did not change, so they are not sent.
    expect(put?.body.own_message_labels).toBeUndefined();
    await expect
      .element(page.getByTestId("layout-source"))
      .toHaveTextContent("The Route's own layout");
    await expect.element(page.getByTestId("layout-unsaved")).not.toBeInTheDocument();
    await expect.element(button("Apply to the Route")).toBeDisabled();
    expect(blocks()).toEqual(["fields", "alerts", "text", "labels"]);
    expect(chips()).toEqual(["severity", "route", "started", "firing_total", "label:cluster"]);
    expect(unload()).toBe(false);
  });

  test("'Labels in the message' sit in place under Key labels and save through own_message_labels", async () => {
    await renderPage();
    const labels = row("Key labels").getByTestId("message-labels");
    await expect
      .element(labels.getByRole("heading", { name: "Labels in the message" }))
      .toBeVisible();
    expect(page.getByTestId("message-labels").elements()).toHaveLength(1);
    await labels.getByRole("button", { name: "+ label" }).click();
    await labels.getByRole("button", { name: "cluster — e.g. prod", exact: true }).click();
    await button("Apply to the Route").click();
    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    expect(server.puts[0]?.body).toMatchObject({
      own_message_labels: true,
      message_labels: ["system", "team", "namespace", "cluster"],
    });
    // A Route that follows Muster's default keeps following it when only its labels change.
    expect(server.puts[0]?.body.own_message_layout).toBeUndefined();
    expect(server.puts[0]?.body.message_layout).toBeUndefined();
    await expect.element(page.getByTestId("layout-source")).toHaveTextContent("Muster's default");
  });

  test("'Up to {N} values' refuses 0 and 21 at the field before a save and takes 1 to 20", async () => {
    await renderPage();
    for (const value of ["0", "21", ""]) {
      await alertsInput().fill(value);
      await expect
        .element(page.getByTestId("layout-alerts-listed-error"))
        .toHaveTextContent("Enter a whole number from 1 to 20.");
      await expect.element(alertsInput()).toHaveAttribute("aria-invalid", "true");
      await expect.element(button("Apply to the Route")).toBeDisabled();
      await expect
        .element(page.getByTestId("layout-blocked"))
        .toHaveTextContent("Fix the value marked below to apply the layout.");
    }
    await alertsInput().fill("3");
    await expect
      .element(page.getByRole("spinbutton", { name: "Up to 3 values", exact: true }))
      .toBeVisible();
    await expect.element(page.getByTestId("layout-alerts-listed-error")).not.toBeInTheDocument();
    await button("Apply to the Route").click();
    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    expect(server.puts[0]?.body.message_layout?.alerts_listed).toBe(3);
    await alertsInput().fill("1");
    await expect
      .element(page.getByRole("spinbutton", { name: "Up to 1 value", exact: true }))
      .toBeVisible();
    await expect.element(button("Apply to the Route")).toBeEnabled();
  });

  test.each(["/message_layout/show_labels", "/message_layout/order", "/message_profile/unknown"])(
    "an ambiguous %s points to the profile without discarding the draft",
    async (pointer) => {
      await renderPage(["routes:read", "routes:write", "message-profiles:read"]);
      await alertsInput().fill("15");
      server.refuse = {
        status: 422,
        errors: [{ pointer, code: "ambiguous_message_profile_field" }],
      };
      await button("Apply to the Route").click();
      const failure = page.getByTestId("layout-failure");
      await expect.element(failure.getByText(en.fieldErrors.ambiguousMessageProfile)).toBeVisible();
      await expect
        .element(failure.getByRole("link"))
        .toHaveAttribute("href", `/routes/${LAYOUT_ROUTE_ID}/message-layout?profile=true`);
      await i18n.changeLanguage("ru");
      await expect.element(failure.getByText(ru.fieldErrors.ambiguousMessageProfile)).toBeVisible();
      await expect.element(alertsInput()).toHaveValue(15);
    },
  );

  test("an ambiguous label keeps the profile link while editing another block", async () => {
    await renderPage(["routes:read", "routes:write", "message-profiles:read"]);
    const labels = row("Key labels").getByTestId("message-labels");
    await labels.getByRole("button", { name: "+ label" }).click();
    await labels.getByRole("button", { name: "cluster — e.g. prod", exact: true }).click();
    await alertsInput().fill("15");
    server.refuse = {
      status: 422,
      errors: [{ pointer: "/message_labels", code: "ambiguous_message_profile_field" }],
    };
    await button("Apply to the Route").click();
    await alertsInput().fill("14");
    await expect
      .element(row("Key labels").getByRole("alert"))
      .toHaveTextContent(en.fieldErrors.ambiguousMessageProfile);
    await expect.element(page.getByTestId("layout-failure").getByRole("link")).toBeVisible();
  });

  test("an ambiguous hidden Alert limit stays marked until corrected", async () => {
    await renderPage(["routes:read", "routes:write", "message-profiles:read"]);
    const toggle = row("Alert list").getByRole("switch", { name: "Alert list", exact: true });
    await alertsInput().fill("15");
    await toggle.click();
    server.refuse = {
      status: 422,
      errors: [
        { pointer: "/message_layout/alerts_listed", code: "ambiguous_message_profile_field" },
      ],
    };
    await button("Apply to the Route").click();
    await expect
      .element(page.getByTestId("layout-hidden-problem"))
      .toHaveTextContent(
        `Alert list — the block is hidden: ${en.fieldErrors.ambiguousMessageProfile} Show it to correct the value.`,
      );
    await toggle.click();
    await expect
      .element(page.getByTestId("layout-alerts-listed-error"))
      .toHaveTextContent(en.fieldErrors.ambiguousMessageProfile);
    await expect.element(page.getByTestId("layout-failure").getByRole("link")).toBeVisible();
    await alertsInput().fill("14");
    await expect.element(page.getByTestId("layout-failure")).not.toBeInTheDocument();
  });

  test("shows the server's out_of_range and too_long at their fields", async () => {
    await renderPage();
    await alertsInput().fill("15");
    server.refuse = {
      status: 422,
      errors: [
        { pointer: "/message_layout/alerts_listed", code: "out_of_range" },
        { pointer: "/message_layout/fields", code: "too_long" },
      ],
    };
    await button("Apply to the Route").click();
    await expect
      .element(page.getByTestId("layout-alerts-listed-error"))
      .toHaveTextContent("This value is out of range.");
    await expect
      .element(page.getByTestId("layout-fields-error"))
      .toHaveTextContent("This value is too long.");
    await expect.element(page.getByTestId("layout-failure")).not.toBeInTheDocument();
    // Editing the number takes its refusal away.
    await alertsInput().fill("14");
    await expect.element(page.getByTestId("layout-alerts-listed-error")).not.toBeInTheDocument();
  });

  test("hiding the Alert list with a number that cannot be saved goes back to the last one that can", async () => {
    await renderPage();
    await alertsInput().fill("7");
    await alertsInput().fill("0");
    await expect.element(button("Apply to the Route")).toBeDisabled();
    await row("Alert list").getByRole("switch", { name: "Alert list", exact: true }).click();
    // Nothing is left to correct out of sight: "Apply" is available and no value is marked.
    await expect.element(page.getByTestId("layout-blocked")).not.toBeInTheDocument();
    await expect.element(button("Apply to the Route")).toBeEnabled();
    await button("Apply to the Route").click();
    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    expect(server.puts[0]?.body.message_layout).toMatchObject({
      show_alerts: false,
      alerts_listed: 7,
    });
    await row("Alert list").getByRole("switch", { name: "Alert list", exact: true }).click();
    await expect.element(alertsInput()).toHaveValue(7);
  });

  test("a refusal of a hidden block shows above the blocks, and in place once the block shows", async () => {
    await renderPage();
    const labels = row("Key labels").getByTestId("message-labels");
    await labels.getByRole("button", { name: "+ label" }).click();
    await labels.getByRole("button", { name: "cluster — e.g. prod", exact: true }).click();
    await row("Key labels").getByRole("switch", { name: "Key labels", exact: true }).click();
    server.refuse = { status: 422, errors: [{ pointer: "/message_labels/3", code: "duplicate" }] };
    await button("Apply to the Route").click();
    const hidden = page.getByTestId("layout-hidden-problem");
    await expect
      .element(
        hidden.getByText(
          "Key labels — the block is hidden: This value is listed twice. Show it to correct the value.",
          { exact: true },
        ),
      )
      .toBeVisible();
    await expect.element(page.getByTestId("layout-failure")).not.toBeInTheDocument();
    // Shown again, the block marks the refusal itself.
    await row("Key labels").getByRole("switch", { name: "Key labels", exact: true }).click();
    await expect.element(hidden).not.toBeInTheDocument();
    await expect
      .element(row("Key labels").getByRole("alert"))
      .toHaveTextContent("This value is listed twice.");
  });

  test("'Reset to default' sends own_message_layout false and shows Muster's default read back", async () => {
    server.route = layoutRoute({
      own_message_layout: true,
      message_layout: routeMessageLayout({
        order: ["fields", "alerts", "text", "labels"],
        fields: [{ field: "firing_total" }],
        show_description: false,
      }),
      own_message_labels: true,
      message_labels: ["cluster"],
    });
    await renderPage();
    await expect
      .element(page.getByTestId("layout-source"))
      .toHaveTextContent("The Route's own layout");
    expect(chips()).toEqual(["firing_total"]);
    // Two buttons "Reset to default", each described by its section: the page's and that of "Labels in the message".
    const resets = page.getByRole("button", { name: "Reset to default", exact: true });
    await expect.poll(() => resets.elements().length).toBe(2);
    const describedBy = resets.elements().map((e) => {
      const id = e.getAttribute("aria-describedby") ?? "";
      return document.getElementById(id)?.textContent;
    });
    expect(describedBy).toEqual(["Message layout · Route Infrastructure", "Labels in the message"]);
    await page.getByTestId("layout-reset").click();
    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    expect(server.puts[0]?.ifMatch).toBe('"1"');
    expect(server.puts[0]?.body.own_message_layout).toBe(false);
    expect(server.puts[0]?.body.message_layout).toBeUndefined();
    expect(server.puts[0]?.body.own_message_labels).toBeUndefined();
    await expect.element(page.getByTestId("layout-source")).toHaveTextContent("Muster's default");
    await expect.poll(chips).toEqual(["severity", "route", "teams", "started"]);
    expect(blocks()).toEqual(["fields", "text", "labels", "alerts"]);
    await expect.element(row("Text").getByRole("switch", { name: "Description" })).toBeChecked();
    // "Labels in the message" keep their own list and their own reset.
    const labels = page.getByTestId("message-labels");
    await expect.element(labels.getByTestId("message-label")).toHaveTextContent("cluster");
    await expect.element(labels.getByRole("button", { name: "Reset to default" })).toBeVisible();
  });

  test("a refused save (412) offers 'Reload the Route', which drops the draft", async () => {
    await renderPage();
    await page.getByRole("switch", { name: "Other links" }).click();
    server.refuse = { status: 412 };
    await button("Apply to the Route").click();
    const stale = page.getByTestId("layout-stale");
    await hasText(stale, "Someone else changed this route. Reload to see the changes.");
    // Meanwhile another Admin saved a layout of the Route's own.
    server.route = {
      ...server.route,
      etag: '"7"',
      own_message_layout: true,
      message_layout: routeMessageLayout({ fields: [{ field: "severity" }] }),
    };
    await stale.getByRole("button", { name: "Reload the Route" }).click();
    await expect.element(stale).not.toBeInTheDocument();
    await expect.poll(chips).toEqual(["severity"]);
    await expect.element(page.getByRole("switch", { name: "Other links" })).toBeChecked();
    await expect.element(page.getByTestId("layout-unsaved")).not.toBeInTheDocument();
    await expect
      .element(page.getByTestId("layout-source"))
      .toHaveTextContent("The Route's own layout");
    expect(server.puts).toHaveLength(1);
  });

  test("leaving with unsaved changes asks first", async () => {
    const router = await renderPage();
    expect(unload()).toBe(false);
    await row("Text").getByRole("switch", { name: "Summary" }).click();
    expect(unload()).toBe(true);
    router.history.push("/elsewhere");
    const dialog = page.getByRole("dialog", { name: "Leave without applying?" });
    await expect.element(dialog).toBeVisible();
    await expect
      .element(dialog.getByText("Your changes to the message layout are not applied to the Route."))
      .toBeVisible();
    // The pointer is still over the inert layer of the modal; the keyboard answers it.
    await press(dialog.getByRole("button", { name: "Stay" }));
    await expect.element(dialog).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/");
    await expect.element(row("Text").getByRole("switch", { name: "Summary" })).not.toBeChecked();
    router.history.push("/elsewhere");
    await press(page.getByRole("dialog").getByRole("button", { name: "Leave", exact: true }));
    await expect.element(page.getByText("Elsewhere")).toBeVisible();
  });
});

describe("a Route with a Root message template", () => {
  test("the blocks it renders say so with a link to its editor, and 'Remove the template' goes with the layout", async () => {
    server.route = layoutRoute({
      policy: {
        ...layoutRoute().policy,
        templates: { root_message: "{{ .Summary }}", line: null, ack_timeout_notice: null },
      },
    });
    await renderPage();
    for (const name of ["Text", "Key labels", "Alert list"]) {
      const note = row(name).getByTestId("layout-templated");
      await expect
        .element(note.getByText("Rendered by the Route's template", { exact: true }))
        .toBeVisible();
      await expect
        .element(note.getByRole("link", { name: "Open the template" }))
        .toHaveAttribute("href", `/routes/${LAYOUT_ROUTE_ID}#route-message-root_message-title`);
      await expect.element(note.getByRole("button", { name: "Remove the template" })).toBeVisible();
    }
    // The fields and their order still apply.
    expect(row("Fields").getByTestId("layout-templated").elements()).toHaveLength(0);
    await expect.element(button("+ field")).toBeEnabled();

    await row("Text").getByRole("button", { name: "Remove the template" }).click();
    await hasText(
      page.getByTestId("layout-template-removed"),
      "The Route's Root message template is removed when you apply the layout.",
    );
    expect(page.getByTestId("layout-templated").elements()).toHaveLength(0);
    await row("Alert list").getByRole("button", { name: "Move up", exact: true }).click();
    await button("Apply to the Route").click();
    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    const body = server.puts[0]?.body;
    expect(body?.policy.templates.root_message).toBeNull();
    expect(body?.policy.templates.line).toBeNull();
    expect(body?.own_message_layout).toBe(true);
    expect(body?.message_layout?.order).toEqual(["fields", "text", "alerts", "labels"]);
    await expect.element(page.getByTestId("layout-template-removed")).not.toBeInTheDocument();
    expect(page.getByTestId("layout-templated").elements()).toHaveLength(0);
  });

  test("'Remove the template' alone keeps the Route on Muster's default", async () => {
    server.route = layoutRoute({
      policy: {
        ...layoutRoute().policy,
        templates: { root_message: "{{ .Summary }}", line: null, ack_timeout_notice: null },
      },
    });
    await renderPage();
    await row("Alert list").getByRole("button", { name: "Remove the template" }).click();
    await button("Apply to the Route").click();
    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    const body = server.puts[0]?.body;
    expect(body?.policy.templates.root_message).toBeNull();
    expect(body?.own_message_layout).toBeUndefined();
    expect(body?.message_layout).toBeUndefined();
    await expect.element(page.getByTestId("layout-source")).toHaveTextContent("Muster's default");
    await expect.element(page.getByTestId("layout-template-removed")).not.toBeInTheDocument();
  });

  test("'Keep the template' takes the removal back", async () => {
    server.route = layoutRoute({
      policy: {
        ...layoutRoute().policy,
        templates: { root_message: "{{ .Summary }}", line: null, ack_timeout_notice: null },
      },
    });
    await renderPage();
    await row("Key labels").getByRole("button", { name: "Remove the template" }).click();
    await button("Keep the template").click();
    expect(page.getByTestId("layout-templated").elements()).toHaveLength(3);
    await expect.element(button("Apply to the Route")).toBeDisabled();
  });
});

describe("read-only", () => {
  test.each([
    { language: "en", source: "Muster's default", own: false },
    { language: "en", source: "The Route's own layout", own: true },
    { language: "ru", source: "Макет Muster по умолчанию", own: false },
  ])(
    "a User without routes:write reads the same blocks: $source",
    async ({ language, source, own }) => {
      await i18n.changeLanguage(language);
      server.route = layoutRoute({
        own_message_layout: own,
        message_layout: own
          ? routeMessageLayout({ order: ["alerts", "fields", "text", "labels"], alerts_listed: 3 })
          : routeMessageLayout(),
        policy: {
          ...layoutRoute().policy,
          templates: { root_message: "{{ .Summary }}", line: null, ack_timeout_notice: null },
        },
      });
      await renderPage(["routes:read"]);
      await expect.element(page.getByTestId("layout-source")).toHaveTextContent(source);
      expect(blocks()).toEqual(
        own ? ["alerts", "fields", "text", "labels"] : ["fields", "text", "labels", "alerts"],
      );
      expect(page.getByRole("switch").elements()).toHaveLength(0);
      expect(page.getByTestId("layout-block-handle").elements()).toHaveLength(0);
      expect(page.getByRole("button").elements()).toHaveLength(0);
      expect(page.getByRole("spinbutton").elements()).toHaveLength(0);
      expect(page.getByTestId("layout-templated").elements()).toHaveLength(3);
      await expect
        .element(page.getByTestId("layout-alerts-listed"))
        .toHaveTextContent(
          language === "ru"
            ? own
              ? "До 3 значений"
              : "До 5 значений"
            : own
              ? "Up to 3 values"
              : "Up to 5 values",
        );
      expect(chips()).toEqual(["severity", "route", "teams", "started"]);
      expect(unload()).toBe(false);
    },
  );
});

describe("in Russian", () => {
  test("the header, the hint, the blocks and the actions", async () => {
    await i18n.changeLanguage("ru");
    await renderPage();
    await expect
      .element(
        page.getByRole("heading", { name: "Макет сообщения · маршрут Infrastructure", level: 1 }),
      )
      .toBeVisible();
    await expect
      .element(page.getByTestId("message-layout-hint"))
      .toHaveTextContent("Применяется ко всем местам доставки маршрута");
    await expect.element(button("Применить к маршруту")).toBeDisabled();
    await expect.element(button("Сбросить к умолчанию")).toBeDisabled();
    await expect
      .element(page.getByRole("heading", { name: "Блоки сверху вниз", level: 2 }))
      .toBeVisible();
    for (const name of ["Поля", "Текст", "Ключевые метки", "Список алертов"]) {
      await expect.element(row(name).getByRole("switch", { name, exact: true })).toBeChecked();
      await expect
        .element(row(name).getByRole("button", { name: "Выше", exact: true }))
        .toBeVisible();
      await expect
        .element(row(name).getByRole("button", { name: "Ниже", exact: true }))
        .toBeVisible();
    }
    await expect.element(button("+ поле")).toBeVisible();
    await expect.element(page.getByRole("switch", { name: "Прочие ссылки" })).toBeChecked();
    await expect
      .element(page.getByRole("spinbutton", { name: "До 5 значений", exact: true }))
      .toBeVisible();
    await alertsInput().fill("21");
    await expect
      .element(page.getByTestId("layout-alerts-listed-error"))
      .toHaveTextContent("Введите целое число от 1 до 20.");
  });
});

const PREVIEWING: Permission[] = ["routes:read", "routes:write", "templates:preview"];

describe("the preview beside the blocks", () => {
  test("renders the draft before it is saved, and asks again once it is applied", async () => {
    await renderPage(PREVIEWING);
    const slot = page.getByTestId("message-layout-preview-slot");
    await expect
      .element(slot.getByRole("heading", { name: "Preview on real Alert Groups", level: 2 }))
      .toBeVisible();
    await expect.element(slot.getByTestId("layout-mattermost")).toBeVisible();
    expect(server.previews.at(-1)).toMatchObject({
      kind: "root_message",
      route_id: LAYOUT_ROUTE_ID,
      template: "",
      message_layout: routeMessageLayout(),
    });
    await row("Text").getByRole("switch", { name: "Description" }).click();
    await vi.waitFor(() =>
      expect(server.previews.at(-1)?.message_layout?.show_description).toBe(false),
    );
    // Nothing is saved for the preview.
    expect(server.puts).toHaveLength(0);
    const asked = server.previews.length;
    await button("Apply to the Route").click();
    await vi.waitFor(() => expect(server.puts).toHaveLength(1));
    // The saved Route renders anew: the previews of its old version are out of date.
    await vi.waitFor(() => expect(server.previews.length).toBeGreaterThan(asked));
  });

  test("previews the Route's template unless the draft removes it", async () => {
    server.route = layoutRoute({
      policy: {
        ...layoutRoute().policy,
        templates: { root_message: "Custom {{ .Title }}", line: null, ack_timeout_notice: null },
      },
    });
    await renderPage(PREVIEWING);
    await vi.waitFor(() => expect(server.previews.at(-1)?.template).toBe("Custom {{ .Title }}"));
    await row("Alert list").getByRole("button", { name: "Remove the template" }).click();
    await vi.waitFor(() => expect(server.previews.at(-1)?.template).toBe(""));
    expect(server.puts).toHaveLength(0);
  });
});

/** The keys of a subtree of a translation file, without the plural suffixes. */
function keysOf(tree: unknown, prefix = ""): string[] {
  if (typeof tree !== "object" || tree === null) {
    return [prefix.replace(/_(zero|one|two|few|many|other)$/u, "")];
  }
  const keys = Object.entries(tree).flatMap(([key, value]) =>
    keysOf(value, prefix === "" ? key : `${prefix}.${key}`),
  );
  return [...new Set(keys)].toSorted();
}

describe("the texts of the preview", () => {
  test("every text of the preview and the test message exists in English and Russian", () => {
    expect(keysOf(ru.routes.messageLayout.preview)).toEqual(
      keysOf(en.routes.messageLayout.preview),
    );
    expect(keysOf(ru.routes.messageLayout.test)).toEqual(keysOf(en.routes.messageLayout.test));
    expect(keysOf(en.routes.messageLayout.preview)).toContain("shortenedDescription");
  });

  test("in Russian, the pane's texts and the Route's language for the message", async () => {
    await i18n.changeLanguage("ru");
    await renderPage(PREVIEWING);
    const slot = page.getByTestId("message-layout-preview-slot");
    await expect
      .element(slot.getByRole("heading", { name: "Превью на реальных группах алертов" }))
      .toBeVisible();
    await expect.element(slot.getByRole("button", { name: "Найти по номеру" })).toBeVisible();
    await expect.element(slot.getByLabelText("Кнопки как в")).toBeVisible();
    await expect.element(slot.getByTestId("layout-preview-example")).toHaveTextContent("Пример");
    await expect
      .element(slot.getByTestId("layout-length"))
      .toMatchTextContent(/^Длина: 812 \/ 16\s383 \(Mattermost\)$/u);
    await expect.element(slot.getByRole("button", { name: "Показать содержимое" })).toBeVisible();
    // The message is rendered in the Route's language, English, whatever the language of the page.
    expect(server.previews.at(-1)?.language).toBe("en");
  });
});

describe("applyInput", () => {
  test("sends the fields updateRoute requires as read and nothing else for an unchanged draft", () => {
    const route = layoutRoute();
    const input = applyInput(
      route,
      draftOf(route.message_layout),
      {
        own: false,
        names: [...route.message_labels],
      },
      false,
    );
    expect(input).toEqual({
      name: route.name,
      matchers: route.matchers,
      group_key: route.group_key,
      policy: route.policy,
    });
  });

  test("removes the template without making Muster's default a layout of the Route's own", () => {
    const route = layoutRoute({
      policy: {
        ...layoutRoute().policy,
        templates: {
          root_message: "{{ .Summary }}",
          line: "{{ .Labels.pod }}",
          ack_timeout_notice: null,
        },
      },
    });
    const labels = { own: false, names: [...route.message_labels] };
    const input = applyInput(route, draftOf(route.message_layout), labels, true);
    expect(input.policy.templates).toEqual({
      root_message: null,
      line: "{{ .Labels.pod }}",
      ack_timeout_notice: null,
    });
    expect(input.own_message_layout).toBeUndefined();
    expect(input.message_layout).toBeUndefined();
    // With a changed layout, both go in the same input.
    const moved = { ...draftOf(route.message_layout), showLinks: false };
    const both = applyInput(route, moved, labels, true);
    expect(both.policy.templates.root_message).toBeNull();
    expect(both.own_message_layout).toBe(true);
    expect(both.message_layout?.show_links).toBe(false);
  });
});

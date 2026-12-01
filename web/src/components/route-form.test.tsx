// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Route editor's Destinations, its option "Also to the Teams from the label" and the hint under the Group key in a
// real browser, against a stubbed API (C-26.FR-1, FR-2, FR-12, AC-9): a save sends `destination_entries` with the
// conditions, `deliver_to_teams` and `run_team_chains` as the form shows them, the other fields as the Route had them,
// and no `destination_ids`; the checks of the API are repeated before the send (a Destination named twice, more than 100
// entries); a refusal lands at the entry it names; a conflict (412) shows the editor's one banner with Reload; the hint
// under the Group key follows the option and "Add team to the key" ends it; the read-only editor shows the same as text.
// The section "Loud and Quiet" (C-36.FR-9, FR-11, AC-1, AC-10): a new Route takes the ticks of its profile, turning the
// ack timeout on ticks "Ack timeout" while a stored Route's first render ticks nothing, a save always sends both fields,
// a refusal lands in the section, and without routes:write the section shows the same ticks, unavailable.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type {
  MentionEvent,
  Permission,
  Route,
  RouteInput,
  RoutePolicy,
  Session,
} from "../api/gen/model";
import i18n from "../i18n";
import { ApiError, SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { mattermostConnection } from "../test/fixtures/connections";
import { mattermostDestination } from "../test/fixtures/destinations";
import { RouteForm } from "./route-form";

const CONNECTION = mattermostConnection({ id: "CN000000000MMA", name: "mm-lab" });
const CRITICAL = mattermostDestination({
  id: "DS000000000ICR",
  name: "infra-critical",
  connection_id: CONNECTION.id,
  channel_name: "infra-crit",
});
const NOTICE = mattermostDestination({
  id: "DS000000000INO",
  name: "infra-notice",
  connection_id: CONNECTION.id,
  channel_name: "infra-notice",
});
const OTHER = mattermostDestination({
  id: "DS000000000OTH",
  name: "other",
  connection_id: CONNECTION.id,
  channel_name: "other",
});

/** The seven Loud events of the Paging profile, in the order of MentionEvent. */
const ALL_LOUD: MentionEvent[] = [
  "new_alert_group",
  "new_alerts",
  "reopen",
  "ack_timeout",
  "snooze_ended",
  "rise_to_urgent",
  "storm_started",
];

function routeOf(overrides: Partial<Route> = {}): Route {
  return {
    id: "RT0000000000IN",
    name: "Infrastructure",
    description: "",
    matchers: [{ label: "category", op: "=", value: "infra" }],
    minimum_severity: "none",
    urgent: false,
    group_key: ["alertname", "system"],
    destination_entries: [
      { destination_id: CRITICAL.id, severity_condition: "critical" },
      { destination_id: NOTICE.id, severity_condition: "below_critical" },
    ],
    destination_ids: [CRITICAL.id, NOTICE.id],
    chain_entries: [],
    chains: [],
    deliver_to_teams: false,
    run_team_chains: true,
    own_message_labels: false,
    message_labels: [],
    own_message_layout: false,
    message_layout: {
      order: ["fields", "text", "labels", "alerts"],
      fields: [{ field: "severity" }, { field: "route" }, { field: "teams" }, { field: "started" }],
      show_summary: true,
      show_description: true,
      show_labels: true,
      show_alerts: true,
      alerts_listed: 5,
      show_links: true,
    },
    owning_team: null,
    position: 2,
    is_default: false,
    destinations: [CRITICAL, NOTICE].map((d) => ({
      id: d.id,
      name: d.name,
      type: d.type,
      health: d.health,
    })),
    storm_active: false,
    open_alert_group_count: 0,
    created_at: "2026-10-13T09:00:00Z",
    etag: '"1"',
    policy: {
      reopen_window_seconds: 900,
      grace_period_seconds: 900,
      urgent_rise_removes_ack: true,
      snooze_durations_seconds: [3600],
      thread_batching_window_seconds: 60,
      storm_threshold: 20,
      language: "en",
      templates: { root_message: null, line: null, ack_timeout_notice: null },
      ack_timeout: { enabled: true, first_interval_seconds: 900 },
      reminders: { enabled: true, first_interval_seconds: 14400, cap_seconds: 86400 },
      auto_unacknowledge: false,
      loud_events: ALL_LOUD,
      new_alerts_remove_ack: false,
    },
    ...overrides,
  };
}

function reply(body: unknown): Promise<Response> {
  return Promise.resolve(
    new Response(JSON.stringify(body), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    }),
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    if (url.startsWith("/api/v1/destinations")) {
      return reply({ items: [CRITICAL, NOTICE, OTHER], next_cursor: null });
    }
    if (url.startsWith("/api/v1/connections")) {
      return reply({ items: [CONNECTION], next_cursor: null });
    }
    if (url === "/api/v1/organization") {
      return reply({ team_label: "team" });
    }
    if (url.startsWith("/api/v1/teams")) {
      return reply({ items: [], next_cursor: null });
    }
    return reply({ items: [], next_cursor: null });
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

type Save = (input: RouteInput) => Promise<unknown>;

async function renderForm(
  route: Route,
  options: {
    save?: Save;
    readOnly?: boolean;
    base?: RouteInput;
    /** A new Route: the form starts from route as its base, with no stored Route. */
    create?: boolean;
  } = {},
) {
  const save = vi.fn<Save>(options.save ?? (() => Promise.resolve({})));
  const onReload = vi.fn();
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const permissions: Permission[] = [
    "routes:read",
    "routes:write",
    "destinations:read",
    "connections:read",
    "teams:read",
  ];
  const read: SessionRead = {
    session: {
      state: "active",
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the form reads only the Permissions
      user: { id: "US0000000000ME", name: "Me", time_zone: "UTC" } as Session["user"],
      csrf_token: "csrf",
      expires_at: "2026-10-13T19:00:00Z",
      idle_expires_at: "2026-10-13T19:00:00Z",
      docs_version: "latest",
      method: "local",
      permissions,
    },
    ended: false,
  };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  const root = createRootRoute({
    component: () => (
      <RouteForm
        base={options.base ?? route}
        route={options.create === true ? undefined : route}
        readOnly={options.readOnly}
        submitLabel="Save"
        save={save}
        onReload={onReload}
        onCancel={() => {}}
      />
    ),
  });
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
  return { save, onReload };
}

const rows = () => page.getByTestId("route-destination");
const condition = (id: string) => page.getByTestId(`route-destination-condition-${id}`);
const lastInput = (save: ReturnType<typeof vi.fn<Save>>): RouteInput => {
  const call = save.mock.calls.at(-1);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the form saves a RouteInput
  return call?.[0] as RouteInput;
};

describe("the Route editor's Destinations and Teams option", () => {
  test("saves the entries, the option and the sub-option as shown, and the other fields as read", async () => {
    const { save } = await renderForm(routeOf());
    await expect.element(rows().first()).toBeVisible();
    await expect.element(condition(CRITICAL.id)).toHaveValue("critical");
    await expect.element(condition(NOTICE.id)).toHaveValue("below_critical");
    await page.getByLabelText("Add a Destination").selectOptions(OTHER.id);
    await condition(OTHER.id).selectOptions("critical");
    await condition(NOTICE.id).selectOptions("any");
    await page.getByTestId("route-deliver-to-teams").click();
    await page.getByTestId("route-run-team-chains").click();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    const input = lastInput(save);
    expect(input.destination_entries).toEqual([
      { destination_id: CRITICAL.id, severity_condition: "critical" },
      { destination_id: NOTICE.id, severity_condition: "any" },
      { destination_id: OTHER.id, severity_condition: "critical" },
    ]);
    expect(input.deliver_to_teams).toBe(true);
    expect(input.run_team_chains).toBe(false);
    expect(input).not.toHaveProperty("destination_ids");
    expect(input.group_key).toEqual(["alertname", "system"]);
    expect(input.name).toBe("Infrastructure");
  });

  test("shows the Destinations by name, as the API lists them, though the entries come in another order", async () => {
    // The API gives the entries by Destination id and the Destinations by name.
    const byId = [NOTICE, CRITICAL, OTHER].map((d) => ({
      destination_id: d.id,
      severity_condition: "any" as const,
    }));
    const route = routeOf({
      destination_entries: byId,
      destinations: [CRITICAL, NOTICE, OTHER].map((d) => ({
        id: d.id,
        name: d.name,
        type: d.type,
        health: d.health,
      })),
    });
    const { save } = await renderForm(route);
    await expect.element(rows().first()).toBeVisible();
    expect(
      rows()
        .elements()
        .map((row) => row.querySelector("a")?.textContent),
    ).toEqual(["infra-critical", "infra-notice", "other"]);
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(lastInput(save).destination_entries?.map((e) => e.destination_id)).toEqual([
      CRITICAL.id,
      NOTICE.id,
      OTHER.id,
    ]);
  });

  test("starts a Route stored with destination_ids alone with any severity", async () => {
    const stored = routeOf();
    Reflect.deleteProperty(stored, "destination_entries");
    const { save } = await renderForm(stored);
    await expect.element(condition(CRITICAL.id)).toHaveValue("any");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(lastInput(save).destination_entries).toEqual([
      { destination_id: CRITICAL.id, severity_condition: "any" },
      { destination_id: NOTICE.id, severity_condition: "any" },
    ]);
  });

  test("refuses a Destination named twice before sending, at its row", async () => {
    const entries = [
      { destination_id: CRITICAL.id, severity_condition: "any" },
      { destination_id: CRITICAL.id, severity_condition: "critical" },
    ] as const;
    const { save } = await renderForm(routeOf({ destination_entries: [...entries] }));
    await expect.element(rows().first()).toBeVisible();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect
      .element(rows().nth(1).getByRole("alert"))
      .toHaveTextContent("This Destination is listed twice.");
    expect(save).not.toHaveBeenCalled();
    // Removing one of them ends the refusal and lets the save go.
    await page.getByRole("button", { name: "Remove infra-critical" }).first().click();
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
  });

  test("refuses more than 100 entries before sending", async () => {
    const many = Array.from({ length: 101 }, (_, i) => ({
      destination_id: `DS${String(i).padStart(12, "0")}`,
      severity_condition: "any" as const,
    }));
    const { save } = await renderForm(routeOf({ destination_entries: many }));
    await expect.element(rows().first()).toBeVisible();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect.element(page.getByRole("alert").first()).toBeVisible();
    expect(save).not.toHaveBeenCalled();
    await expect.element(page.getByLabelText("Add a Destination")).toBeDisabled();
  });

  test("shows a refusal of an entry at the entry the server names", async () => {
    const save = vi.fn<Save>(() =>
      Promise.reject(
        new ApiError(
          422,
          {
            type: "about:blank",
            title: "Unprocessable",
            status: 422,
            code: "validation_failed",
            errors: [{ pointer: "/destination_entries/1/destination_id", code: "duplicate" }],
          },
          undefined,
        ),
      ),
    );
    await renderForm(routeOf(), { save });
    await expect.element(rows().first()).toBeVisible();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect
      .element(rows().nth(1).getByRole("alert"))
      .toHaveTextContent("This Destination is listed twice.");
    expect(rows().nth(0).getByRole("alert").elements()).toHaveLength(0);
    // The refusal is at the row, and no second alert repeats it.
    expect(page.getByRole("alert").elements()).toHaveLength(1);
  });

  test("a conflict shows the one banner with Reload, and Reload asks the page", async () => {
    const save = vi.fn<Save>(() =>
      Promise.reject(
        new ApiError(412, { type: "about:blank", title: "Precondition", status: 412 }, undefined),
      ),
    );
    const { onReload } = await renderForm(routeOf(), { save });
    await expect.element(rows().first()).toBeVisible();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect
      .element(page.getByText("Someone else changed this route. Reload to see the changes."))
      .toBeVisible();
    expect(page.getByRole("alert").elements()).toHaveLength(1);
    await page.getByRole("button", { name: "Reload" }).click();
    expect(onReload).toHaveBeenCalledOnce();
  });

  test("shows the hint under the Group key while the option is on and the key lacks the label", async () => {
    const { save } = await renderForm(routeOf({ deliver_to_teams: true }));
    await expect.element(page.getByTestId("shared-key-hint")).toBeVisible();
    await page.getByRole("button", { name: "Add team to the key" }).click();
    expect(document.activeElement?.id).toBe("route-group-key");
    expect(page.getByTestId("shared-key-hint").elements()).toHaveLength(0);
    expect(
      page
        .getByTestId("group-key-label")
        .elements()
        .map((c) => c.textContent?.trim()),
    ).toEqual(["alertname", "system", "team"]);
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(lastInput(save).group_key).toEqual(["alertname", "system", "team"]);
    expect(lastInput(save).deliver_to_teams).toBe(true);
  });

  test("shows the Destinations, conditions and the option as text without routes:write", async () => {
    await renderForm(routeOf({ deliver_to_teams: true }), { readOnly: true });
    await expect.element(page.getByTestId("route-read-only")).toBeVisible();
    await expect.element(condition(CRITICAL.id)).toHaveTextContent("Severity = critical");
    await expect.element(condition(NOTICE.id)).toHaveTextContent("Severity < critical");
    await expect.element(page.getByTestId("route-deliver-to-teams")).toHaveTextContent("On");
    await expect.element(page.getByTestId("route-run-team-chains")).toHaveTextContent("On");
    expect(page.getByRole("button", { name: "Save" }).elements()).toHaveLength(0);
    expect(page.getByRole("switch").elements()).toHaveLength(0);
    expect(page.getByTestId("route-delivery-preview").elements()).toHaveLength(0);
  });
});

const labelsRoute = (overrides: Partial<Route> = {}) =>
  routeOf({
    own_message_labels: false,
    message_labels: ["system", "team", "namespace"],
    ...overrides,
  });

describe("the Route editor's Labels in the message", () => {
  beforeEach(() => {
    const base = vi.mocked(window.fetch).getMockImplementation();
    vi.mocked(window.fetch).mockImplementation((input, init) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      if (url.endsWith("/label-suggestions")) {
        return reply({
          items: [{ label: "cluster", example_value: "prod-eu", alert_group_count: 2 }],
        });
      }
      return base === undefined ? reply({ items: [] }) : base(input, init);
    });
  });

  test("shows the computed list, and a save that did not touch it sends own_message_labels false alone", async () => {
    const { save } = await renderForm(labelsRoute());
    const chips = page.getByTestId("message-label");
    await expect.element(chips.first()).toBeVisible();
    expect(chips.elements().map((c) => c.textContent?.trim())).toEqual([
      "system",
      "team",
      "namespace",
    ]);
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    const input = lastInput(save);
    expect(input.own_message_labels).toBe(false);
    expect(input).not.toHaveProperty("message_labels");
  });

  test("a label chosen from the suggestions is sent with the list as own", async () => {
    const { save } = await renderForm(labelsRoute());
    await expect.element(page.getByTestId("message-label").first()).toBeVisible();
    await page.getByRole("button", { name: "Remove team from the message" }).click();
    await page.getByRole("button", { name: "+ label" }).click();
    await page.getByRole("button", { name: "cluster — e.g. prod-eu" }).click();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    const input = lastInput(save);
    expect(input.own_message_labels).toBe(true);
    expect(input.message_labels).toEqual(["system", "namespace", "cluster"]);
  });

  test("Reset to default on an own list sends own_message_labels false and no list", async () => {
    const { save } = await renderForm(
      labelsRoute({ own_message_labels: true, message_labels: ["cluster"] }),
    );
    await expect.element(page.getByTestId("message-label").first()).toBeVisible();
    await page.getByRole("button", { name: "Reset to default" }).click();
    await expect
      .element(page.getByText("The default list shows here once you save the Route."))
      .toBeVisible();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    const input = lastInput(save);
    expect(input.own_message_labels).toBe(false);
    expect(input).not.toHaveProperty("message_labels");
  });

  test("an unchanged own list is sent as it was read", async () => {
    const { save } = await renderForm(
      labelsRoute({ own_message_labels: true, message_labels: ["pod", "cluster"] }),
    );
    await expect.element(page.getByTestId("message-label").first()).toBeVisible();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await vi.waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(lastInput(save).message_labels).toEqual(["pod", "cluster"]);
    expect(lastInput(save).own_message_labels).toBe(true);
  });

  test("shows a refusal of the list under it, and clears it when the list changes", async () => {
    const save = vi.fn<Save>(() =>
      Promise.reject(
        new ApiError(
          422,
          {
            type: "about:blank",
            title: "Unprocessable",
            status: 422,
            code: "validation_failed",
            errors: [{ pointer: "/message_labels/1", code: "duplicate" }],
          },
          undefined,
        ),
      ),
    );
    await renderForm(
      labelsRoute({ own_message_labels: true, message_labels: ["pod", "cluster"] }),
      {
        save,
      },
    );
    await expect.element(page.getByTestId("message-label").first()).toBeVisible();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    const section = page.getByTestId("message-labels");
    await expect.element(section.getByRole("alert")).toBeVisible();
    await page.getByRole("button", { name: "Remove pod from the message" }).click();
    expect(section.getByRole("alert").elements()).toHaveLength(0);
  });

  test("a form that is read-only shows the list without controls", async () => {
    await renderForm(labelsRoute({ own_message_labels: true, message_labels: ["pod"] }), {
      readOnly: true,
    });
    await expect.element(page.getByTestId("message-label").first()).toBeVisible();
    expect(page.getByRole("button", { name: "+ label" }).elements()).toHaveLength(0);
    expect(page.getByRole("button", { name: "Reset to default" }).elements()).toHaveLength(0);
  });

  test("the list is part of the version: a newer version reloads through the editor's Reload", async () => {
    const { onReload } = await renderForm(labelsRoute(), {
      save: () =>
        Promise.reject(
          new ApiError(412, { type: "about:blank", title: "Precondition", status: 412 }, undefined),
        ),
    });
    await expect.element(page.getByTestId("message-label").first()).toBeVisible();
    await page.getByRole("button", { name: "Remove team from the message" }).click();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect
      .element(page.getByText("Someone else changed this route. Reload to see the changes."))
      .toBeVisible();
    expect(
      page
        .getByRole("alert")
        .elements()
        .filter((e) => e.textContent?.includes("Someone else")),
    ).toHaveLength(1);
    await page.getByRole("button", { name: "Reload" }).click();
    expect(onReload).toHaveBeenCalledOnce();
  });
});

const LOUD_BOXES = [
  "New Alert Group",
  "New Alerts",
  "Reopen",
  "Ack timeout",
  "End of Snooze",
  "Rise to critical",
  "Start of a Storm",
];

/** The Informational profile's policy: no ack timeout, no Reminders, Loud only for a new Alert Group. */
function informational(policy: RoutePolicy): RoutePolicy {
  return {
    ...policy,
    ack_timeout: { ...policy.ack_timeout, enabled: false },
    reminders: { ...policy.reminders, enabled: false },
    loud_events: ["new_alert_group"],
    new_alerts_remove_ack: false,
  };
}

const loudQuiet = () => page.getByTestId("route-loud-quiet");
const box = (name: string) => loudQuiet().getByRole("checkbox", { name, exact: true });
const removeAck = () => box("New Alerts remove the acknowledgement");
const ticks = () =>
  LOUD_BOXES.map((name) => {
    const input = box(name).element();
    return input instanceof HTMLInputElement && input.checked;
  });
const clickSave = () => page.getByRole("button", { name: "Save", exact: true }).click();

describe("the Route editor's Loud and Quiet", () => {
  test("a new Route from the Informational profile ticks only New Alert Group and stores it", async () => {
    const route = routeOf();
    const { save: saved } = await renderForm(
      { ...route, policy: informational(route.policy) },
      {
        create: true,
      },
    );
    await expect.element(page.getByRole("group", { name: "Loud and Quiet" })).toBeVisible();
    expect(ticks()).toEqual([true, false, false, false, false, false, false]);
    await expect.element(box("Ack timeout")).toBeDisabled();
    await expect
      .element(box("Ack timeout"))
      .toHaveAccessibleDescription("The ack timeout is off on this Route");
    await expect.element(removeAck()).not.toBeChecked();
    await clickSave();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    expect(lastInput(saved).policy).toMatchObject({
      loud_events: ["new_alert_group"],
      new_alerts_remove_ack: false,
    });
  });

  test("a new Route from the Paging profile ticks all seven and leaves the acknowledgement", async () => {
    await renderForm(routeOf(), { create: true });
    await expect.element(box("New Alert Group")).toBeChecked();
    expect(ticks()).toEqual([true, true, true, true, true, true, true]);
    await expect.element(removeAck()).not.toBeChecked();
    await expect.element(box("Ack timeout")).toBeEnabled();
  });

  test("turning the ack timeout on ticks Ack timeout, which may be unticked before saving", async () => {
    const route = routeOf();
    const { save: saved } = await renderForm(
      { ...route, policy: informational(route.policy) },
      {
        create: true,
      },
    );
    await expect.element(box("Ack timeout")).toBeDisabled();
    await page.getByRole("switch", { name: "Ack timeout", exact: true }).click();
    await expect.element(box("Ack timeout")).toBeEnabled();
    await expect.element(box("Ack timeout")).toBeChecked();
    await box("Ack timeout").click();
    await expect.element(box("Ack timeout")).not.toBeChecked();
    await clickSave();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    expect(lastInput(saved).policy).toMatchObject({
      ack_timeout: { enabled: true },
      loud_events: ["new_alert_group"],
    });
  });

  test("a stored Route keeps its Ack timeout tick as stored, with the ack timeout on or off", async () => {
    const quietAck = ALL_LOUD.filter((e) => e !== "ack_timeout");
    const route = routeOf();
    const { save: saved } = await renderForm({
      ...route,
      policy: { ...route.policy, loud_events: quietAck, new_alerts_remove_ack: true },
    });
    await expect.element(box("Ack timeout")).toBeEnabled();
    await expect.element(box("Ack timeout")).not.toBeChecked();
    await expect.element(removeAck()).toBeChecked();
    await clickSave();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    expect(lastInput(saved).policy).toMatchObject({
      loud_events: quietAck,
      new_alerts_remove_ack: true,
    });
  });

  test("an unavailable Ack timeout of a stored Route keeps its tick, and a change is saved", async () => {
    const route = routeOf();
    const { save: saved } = await renderForm({
      ...route,
      policy: { ...informational(route.policy), loud_events: ALL_LOUD },
    });
    await expect.element(box("Ack timeout")).toBeDisabled();
    await expect.element(box("Ack timeout")).toBeChecked();
    await box("Reopen").click();
    await removeAck().click();
    await clickSave();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    expect(lastInput(saved).policy).toMatchObject({
      ack_timeout: { enabled: false },
      loud_events: ALL_LOUD.filter((e) => e !== "reopen"),
      new_alerts_remove_ack: true,
    });
  });

  test("a Route read without the two fields shows all seven Loud and saves both", async () => {
    const route = routeOf();
    const { loud_events: _loud, new_alerts_remove_ack: _remove, ...earlier } = route.policy;
    const { save: saved } = await renderForm({ ...route, policy: earlier });
    await expect.element(box("New Alert Group")).toBeChecked();
    expect(ticks()).toEqual([true, true, true, true, true, true, true]);
    await clickSave();
    await vi.waitFor(() => expect(saved).toHaveBeenCalledOnce());
    expect(lastInput(saved).policy).toMatchObject({
      loud_events: ALL_LOUD,
      new_alerts_remove_ack: false,
    });
  });

  test("a refusal of the two fields lands in the section", async () => {
    const save422 = vi.fn<Save>(() =>
      Promise.reject(
        new ApiError(
          422,
          {
            type: "about:blank",
            title: "Unprocessable",
            status: 422,
            code: "validation_failed",
            errors: [
              { pointer: "/policy/loud_events/1", code: "duplicate" },
              { pointer: "/policy/new_alerts_remove_ack", code: "invalid" },
            ],
          },
          undefined,
        ),
      ),
    );
    await renderForm(routeOf(), { save: save422 });
    await expect.element(box("New Alert Group")).toBeChecked();
    await clickSave();
    await expect
      .element(loudQuiet().getByRole("alert"))
      .toHaveTextContent("This value is listed twice.");
    await expect.element(removeAck()).toHaveAttribute("aria-invalid", "true");
    expect(page.getByRole("alert").elements()).toHaveLength(1);
  });

  test("without routes:write the section shows the same ticks, unavailable, with Learn more", async () => {
    const route = routeOf();
    await renderForm(
      {
        ...route,
        policy: {
          ...route.policy,
          loud_events: ["new_alert_group", "reopen"],
          new_alerts_remove_ack: true,
        },
      },
      { readOnly: true },
    );
    await expect.element(page.getByTestId("route-read-only")).toBeVisible();
    await expect.element(box("New Alert Group")).toBeChecked();
    expect(ticks()).toEqual([true, false, true, false, false, false, false]);
    for (const name of [...LOUD_BOXES, "New Alerts remove the acknowledgement"]) {
      await expect.element(box(name)).toBeDisabled();
    }
    await expect.element(removeAck()).toBeChecked();
    await expect
      .element(
        loudQuiet().getByRole("link", { name: "Learn more: Loud and Quiet (opens in a new tab)" }),
      )
      .toBeVisible();
  });
});

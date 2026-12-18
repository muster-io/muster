// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The filters of the Alert Group list in a real browser, against a stubbed API: every filter set through its control
// lands in the URL, the URL read back in a new router shows the same filters, and the view's request names them; the
// "Unclaimed" quick filter sets the same value as its checkbox. The Team filter and the "My Teams" quick filter keep `team`
// in the URL (C-25.FR-2, C-25.AC-11), and the filter "Kept back" keeps `kept_back` (C-34.FR-20). A Matcher the server
// refuses leaves the URL as it was.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  defaultParseSearch,
  defaultStringifySearch,
  useLocation,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { Session } from "../api/gen/model";
import i18n from "../i18n";
import {
  type AlertGroupSearch,
  activeFilterCount,
  alertGroupSearchSchema,
  compact,
  countParams,
  listParams,
} from "../lib/alert-group-search";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { AlertGroupFilters, MyTeamsToggle, UnclaimedToggle } from "./alert-group-filters";

const ROUTES = [
  { id: "RT0000000000K8", name: "k8s", is_default: false },
  { id: "RT00000000000D", name: "Default", is_default: true },
];
const INTEGRATIONS = [
  { id: "NT0000000000AM", name: "prod-am" },
  { id: "NT0000000000LB", name: "lab" },
];

const DIRECTORY = [
  { id: "SR0000000IVAN", name: "Ivan", login: "ivan", deactivated: false },
  { id: "SR0000000PETR", name: "Petr", login: "petr", deactivated: false },
];

const TEAMS = [
  { id: "TM0000000000PA", name: "payments", slug: "payments" },
  { id: "TM0000000000SE", name: "search", slug: "search" },
];

let requests: URL[] = [];

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": status < 300 ? "application/json" : "application/problem+json" },
  });
}

beforeEach(async () => {
  requests = [];
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    requests.push(url);
    if (url.pathname === "/api/v1/routes") {
      return Promise.resolve(json(200, { items: ROUTES }));
    }
    if (url.pathname === "/api/v1/teams") {
      return Promise.resolve(json(200, { items: TEAMS, next_cursor: null }));
    }
    if (url.pathname === "/api/v1/integrations") {
      return Promise.resolve(json(200, { items: INTEGRATIONS, next_cursor: null }));
    }
    if (url.pathname === "/api/v1/user-directory") {
      return Promise.resolve(json(200, { items: DIRECTORY, next_cursor: null }));
    }
    const labels = url.searchParams.getAll("label");
    const bad = labels.findIndex((l) => l.includes("["));
    if (bad >= 0) {
      return Promise.resolve(
        json(400, {
          type: "about:blank",
          title: "Validation failed",
          status: 400,
          errors: [{ pointer: `/query/label/${bad}`, code: "invalid_regex", detail: "missing ]" }],
        }),
      );
    }
    return Promise.resolve(
      json(200, { firing: 1, acknowledged: 0, snoozed: 0, resolved: 2, all: 3 }),
    );
  });
});

afterEach(() => {
  vi.restoreAllMocks();
});

const SESSION: SessionRead = {
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the filters read only the Permissions
  session: { state: "active", permissions: ["routes:read", "integrations:read"] } as Session,
  ended: false,
};

/**
 * The filters on a page whose search parameters are those of the list, in a router at href. The page reads and writes
 * the address as the list route does: through the schema and the router's own search serialization.
 */
async function renderAt(href: string) {
  const history = createMemoryHistory({ initialEntries: [href] });
  const rootRoute = createRootRoute();
  const listRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/alert-groups",
    validateSearch: alertGroupSearchSchema,
    component: function Page() {
      const location = useLocation();
      const search = alertGroupSearchSchema.parse(defaultParseSearch(location.searchStr));
      const update = (patch: Partial<AlertGroupSearch>) =>
        history.replace(`/alert-groups${defaultStringifySearch(compact({ ...search, ...patch }))}`);
      return (
        <>
          <MyTeamsToggle value={search.team} onChange={(team) => update({ team })} />
          <UnclaimedToggle
            value={search.unclaimed}
            onChange={(unclaimed) => update({ unclaimed })}
          />
          <AlertGroupFilters search={search} showColumns onChange={update} />
        </>
      );
    },
  });
  const router = createRouter({ routeTree: rootRoute.addChildren([listRoute]), history });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(SESSION_QUERY_KEY, SESSION);
  const screen = await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { router, screen };
}

/** The search parameters of the router's current address, as the list route reads them. */
function searchOf(router: { state: { location: { searchStr: string } } }): AlertGroupSearch {
  return alertGroupSearchSchema.parse(defaultParseSearch(router.state.location.searchStr));
}

describe("search parameters", () => {
  const full: AlertGroupSearch = {
    tab: "firing",
    route: ["RT0000000000K8"],
    integration: ["NT0000000000AM", "NT0000000000LB"],
    severity: ["critical", "warning"],
    urgent: true,
    resolved_by: "system",
    resolve_reason: "gone",
    reopened: false,
    label: ['namespace="payments"', 'pod=~"api-.*"'],
    range: "custom",
    from: "2026-09-01T00:00:00.000Z",
    to: "2026-10-01T00:00:00.000Z",
    q: "42",
    sort: "-last_changed_at",
    columns: ["pod", "namespace"],
  };

  test("round-trip through the URL, a search that looks like a number included", () => {
    const back = alertGroupSearchSchema.parse(defaultParseSearch(defaultStringifySearch(full)));
    expect(back).toEqual(full);
    // A hand-written address: one value of a list, a number as the search, nonsense dropped.
    expect(
      alertGroupSearchSchema.parse(
        defaultParseSearch("?route=RT1&q=7&tab=nonsense&urgent=maybe&severity=fatal"),
      ),
    ).toEqual({ route: ["RT1"], q: "7" });
  });

  test("turn into the request of the list and of the counts", () => {
    expect(listParams(full, 0)).toMatchObject({
      status: ["firing"],
      route: ["RT0000000000K8"],
      resolve_reason: "gone",
      from: full.from,
      to: full.to,
      q: "42",
      sort: "-last_changed_at",
      label_columns: ["pod", "namespace"],
    });
    expect(compact(listParams({}, 0))).toEqual({});
    expect(listParams({ tab: "all" }, 0).status).toEqual([
      "firing",
      "acknowledged",
      "snoozed",
      "resolved",
    ]);
    const now = Date.parse("2026-10-07T12:00:00Z");
    expect(compact(countParams({ range: "30d" }, now))).toEqual({
      from: "2026-09-07T12:00:00.000Z",
    });
    expect(compact(countParams({ range: "1h", resolve_reason: "gone" }, now))).toEqual({
      from: "2026-10-07T11:00:00.000Z",
    });
  });

  test("keep the Delivery problem filter in the URL and send it to the list and the counts", () => {
    const search = alertGroupSearchSchema.parse(defaultParseSearch("?delivery_problem=true"));
    expect(search).toEqual({ delivery_problem: true });
    expect(defaultStringifySearch(search)).toBe("?delivery_problem=true");
    expect(compact(countParams(search, 0))).toEqual({ delivery_problem: true });
    expect(compact(listParams(search, 0))).toEqual({ delivery_problem: true });
    expect(alertGroupSearchSchema.parse(defaultParseSearch("?delivery_problem=no"))).toEqual({});
  });

  test("keep the Team filter in the URL and send it to the list and the counts", () => {
    const search = alertGroupSearchSchema.parse(defaultParseSearch("?team=mine"));
    expect(search).toEqual({ team: "mine" });
    expect(defaultStringifySearch(search)).toBe("?team=mine");
    expect(compact(countParams(search, 0))).toEqual({ team: "mine" });
    expect(compact(listParams(search, 0))).toEqual({ team: "mine" });
    const one = alertGroupSearchSchema.parse(defaultParseSearch("?team=TM0000000000PA"));
    expect(compact(listParams(one, 0))).toEqual({ team: "TM0000000000PA" });
  });

  test("keep the Assignee filter in the URL and send it to the list and the counts", () => {
    const search = alertGroupSearchSchema.parse(defaultParseSearch("?assignee=me"));
    expect(search).toEqual({ assignee: "me" });
    expect(defaultStringifySearch(search)).toBe("?assignee=me");
    expect(compact(countParams(search, 0))).toEqual({ assignee: "me" });
    expect(compact(listParams(search, 0))).toEqual({ assignee: "me" });
    const one = alertGroupSearchSchema.parse(defaultParseSearch("?assignee=SR0000000IVAN"));
    expect(compact(listParams(one, 0))).toEqual({ assignee: "SR0000000IVAN" });
    expect(activeFilterCount(one)).toBe(1);
  });

  test("keep the Unclaimed filter in the URL and send it to the list and the counts", () => {
    const search = alertGroupSearchSchema.parse(defaultParseSearch("?unclaimed=true"));
    expect(search).toEqual({ unclaimed: true });
    expect(defaultStringifySearch(search)).toBe("?unclaimed=true");
    expect(compact(countParams(search, 0))).toEqual({ unclaimed: true });
    expect(compact(listParams(search, 0))).toEqual({ unclaimed: true });
    expect(alertGroupSearchSchema.parse(defaultParseSearch("?unclaimed=no"))).toEqual({});
  });

  test("keep the Kept back filter in the URL as kept_back and send it to the list and the counts", () => {
    const search = alertGroupSearchSchema.parse(defaultParseSearch("?kept_back=true"));
    expect(search).toEqual({ kept_back: true });
    expect(defaultStringifySearch(search)).toBe("?kept_back=true");
    expect(compact(countParams(search, 0))).toEqual({ kept_back: true });
    expect(compact(listParams(search, 0))).toEqual({ kept_back: true });
    expect(activeFilterCount(search)).toBe(1);
    expect(alertGroupSearchSchema.parse(defaultParseSearch("?kept_back=no"))).toEqual({});
  });

  test("keep the Attached filter in the URL as attached and send it to the list and the counts, all being its default", () => {
    for (const value of ["only", "none"] as const) {
      const search = alertGroupSearchSchema.parse(defaultParseSearch(`?attached=${value}`));
      expect(search).toEqual({ attached: value });
      expect(defaultStringifySearch(search)).toBe(`?attached=${value}`);
      expect(compact(countParams(search, 0))).toEqual({ attached: value });
      expect(compact(listParams(search, 0))).toEqual({ attached: value });
      expect(activeFilterCount(search)).toBe(1);
    }
    // All is the default and leaves the URL; a value it does not know is dropped.
    expect(alertGroupSearchSchema.parse(defaultParseSearch("?attached=any"))).toEqual({});
    // Combined with the other filters.
    const both = alertGroupSearchSchema.parse(
      defaultParseSearch("?attached=only&kept_back=true&tab=all"),
    );
    expect(compact(listParams(both, 0))).toEqual({
      attached: "only",
      kept_back: true,
      status: ["firing", "acknowledged", "snoozed", "resolved"],
    });
  });
});

describe("AlertGroupFilters", () => {
  test("puts every filter into the URL, and a new router shows them from it", async () => {
    const { router, screen } = await renderAt("/alert-groups");
    await expect.element(screen.getByRole("option", { name: "k8s" })).toBeInTheDocument();
    await screen.getByLabelText("Routes").selectOptions("k8s");
    await expect.element(screen.getByLabelText("Integrations")).toBeEnabled();
    await expect.element(screen.getByRole("option", { name: "lab" })).toBeInTheDocument();
    await screen.getByLabelText("Integrations").selectOptions("lab");
    await screen.getByLabelText("Severity").selectOptions("critical");
    await screen.getByLabelText("Urgent", { exact: true }).selectOptions("Urgent only");
    await screen.getByLabelText("Resolved by").selectOptions("The system");
    await screen.getByLabelText("Reason").selectOptions("Gone");
    await screen.getByLabelText("Reopened").selectOptions("Reopened at least once");
    await screen.getByRole("checkbox", { name: "Unclaimed" }).click();
    await userEvent.type(
      screen.getByRole("textbox", { name: "Label filters" }),
      'namespace="payments"{Enter}',
    );
    await expect
      .element(screen.getByTestId("matcher-chip"))
      .toHaveTextContent('namespace="payments"');
    await userEvent.type(screen.getByRole("textbox", { name: "Label columns" }), "pod{Enter}");

    const expected: AlertGroupSearch = {
      route: ["RT0000000000K8"],
      integration: ["NT0000000000LB"],
      severity: ["critical"],
      urgent: true,
      resolved_by: "system",
      resolve_reason: "gone",
      reopened: true,
      unclaimed: true,
      label: ['namespace="payments"'],
      columns: ["pod"],
    };
    await expect.poll(() => searchOf(router)).toEqual(expected);
    // The Matcher was checked by the counts the list reads, with the other filters of the view.
    const checked = requests.find((r) => r.searchParams.getAll("label").length === 1);
    expect(checked?.pathname).toBe("/api/v1/alert-group-counts");
    expect(checked?.searchParams.get("urgent")).toBe("true");

    const href = router.state.location.href;
    await screen.unmount();
    const again = await renderAt(href);
    expect(searchOf(again.router)).toEqual(expected);
    const route = again.screen.getByTestId("filter-route");
    await expect.element(route.getByRole("listitem")).toHaveTextContent("k8s");
    await expect
      .element(again.screen.getByTestId("filter-integration").getByRole("listitem"))
      .toHaveTextContent("lab");
    await expect
      .element(again.screen.getByTestId("filter-severity").getByRole("listitem"))
      .toHaveTextContent("critical");
    await expect.element(again.screen.getByLabelText("Urgent", { exact: true })).toHaveValue("yes");
    await expect.element(again.screen.getByLabelText("Resolved by")).toHaveValue("system");
    await expect.element(again.screen.getByLabelText("Reason")).toHaveValue("gone");
    await expect.element(again.screen.getByLabelText("Reopened")).toHaveValue("yes");
    await expect.element(again.screen.getByRole("checkbox", { name: "Unclaimed" })).toBeChecked();
    await expect
      .element(again.screen.getByRole("button", { name: "Unclaimed" }))
      .toHaveAttribute("aria-pressed", "true");
    await expect
      .element(again.screen.getByTestId("matcher-chip"))
      .toHaveTextContent('namespace="payments"');
    await expect.element(again.screen.getByTestId("label-column-chip")).toHaveTextContent("pod");

    // Removing a chip and clearing take the filters out of the URL again.
    await route.getByRole("button", { name: "Remove k8s" }).click();
    await expect.poll(() => searchOf(again.router).route).toBeUndefined();
    await again.screen.getByRole("button", { name: "Clear filters" }).click();
    await expect.poll(() => searchOf(again.router)).toEqual({ columns: ["pod"] });
  });

  test("the Unclaimed quick filter sets and clears the same value as its checkbox", async () => {
    const { router, screen } = await renderAt("/alert-groups");
    const toggle = screen.getByRole("button", { name: "Unclaimed" });
    await expect.element(toggle).toHaveAttribute("aria-pressed", "false");
    await toggle.click();
    await expect.poll(() => searchOf(router)).toEqual({ unclaimed: true });
    expect(router.state.location.searchStr).toBe("?unclaimed=true");
    await expect.element(screen.getByRole("checkbox", { name: "Unclaimed" })).toBeChecked();
    await expect.element(toggle).toHaveAttribute("aria-pressed", "true");
    await toggle.click();
    await expect.poll(() => searchOf(router)).toEqual({});
    await expect.element(screen.getByRole("checkbox", { name: "Unclaimed" })).not.toBeChecked();
  });

  test("the Kept back filter keeps kept_back=true in the URL, shows it from the URL and clears it, in English and Russian", async () => {
    const { router, screen } = await renderAt("/alert-groups");
    const box = screen.getByRole("checkbox", { name: "Kept back" });
    await expect.element(box).not.toBeChecked();
    await box.click();
    await expect.poll(() => searchOf(router)).toEqual({ kept_back: true });
    expect(router.state.location.searchStr).toBe("?kept_back=true");
    await expect.element(box).toBeChecked();

    const href = router.state.location.href;
    await screen.unmount();
    const again = await renderAt(href);
    const shown = again.screen.getByRole("checkbox", { name: "Kept back" });
    await expect.element(shown).toBeChecked();
    await i18n.changeLanguage("ru");
    await expect.element(again.screen.getByRole("checkbox", { name: "Удержано" })).toBeChecked();
    await i18n.changeLanguage("en");
    await shown.click();
    await expect.poll(() => searchOf(again.router)).toEqual({});
    await again.screen.getByRole("checkbox", { name: "Kept back" }).click();
    await again.screen.getByRole("button", { name: "Clear filters" }).click();
    await expect.poll(() => searchOf(again.router)).toEqual({});
  });

  test("the Attached filter keeps only attached or none attached in the URL, shows it from the URL and clears it, in English and Russian", async () => {
    const { router, screen } = await renderAt("/alert-groups");
    const select = screen.getByLabelText("Attached", { exact: true });
    await expect.element(select).toHaveValue("");
    expect([...select.element().querySelectorAll("option")].map((o) => o.textContent)).toEqual([
      "All",
      "Only attached",
      "None attached",
    ]);
    await select.selectOptions("only");
    await expect.poll(() => searchOf(router)).toEqual({ attached: "only" });
    expect(router.state.location.searchStr).toBe("?attached=only");

    const href = router.state.location.href;
    await screen.unmount();
    const again = await renderAt(href);
    const shown = again.screen.getByLabelText("Attached", { exact: true });
    await expect.element(shown).toHaveValue("only");
    await shown.selectOptions("none");
    await expect.poll(() => searchOf(again.router)).toEqual({ attached: "none" });
    await i18n.changeLanguage("ru");
    const russian = again.screen.getByLabelText("Присоединение", { exact: true });
    await expect.element(russian).toHaveValue("none");
    expect([...russian.element().querySelectorAll("option")].map((o) => o.textContent)).toEqual([
      "Все",
      "Только присоединённые",
      "Без присоединённых",
    ]);
    await i18n.changeLanguage("en");
    await again.screen.getByLabelText("Attached", { exact: true }).selectOptions("");
    await expect.poll(() => searchOf(again.router)).toEqual({});
  });

  test("the Assignee filter keeps me or a User in the URL, in English and Russian", async () => {
    const { router, screen } = await renderAt("/alert-groups");
    const select = screen.getByLabelText("Assignee", { exact: true });
    const filter = screen.getByTestId("filter-assignee");
    await expect.element(filter.getByRole("option", { name: "Ivan (ivan)" })).toBeInTheDocument();
    await select.selectOptions("me");
    await expect.poll(() => searchOf(router)).toEqual({ assignee: "me" });
    expect(router.state.location.searchStr).toBe("?assignee=me");
    await expect.element(select).toHaveValue("me");
    await select.selectOptions("Petr (petr)");
    await expect.poll(() => searchOf(router)).toEqual({ assignee: "SR0000000PETR" });
    await screen.getByRole("button", { name: "Clear filters" }).click();
    await expect.poll(() => searchOf(router)).toEqual({});
    await expect.element(select).toHaveValue("");
    await i18n.changeLanguage("ru");
    await expect.element(screen.getByLabelText("Назначенный", { exact: true })).toBeInTheDocument();
    await expect.element(filter.getByRole("option", { name: "я" })).toBeInTheDocument();
  });

  test("a new router shows the Assignee filter from the URL", async () => {
    const { screen } = await renderAt("/alert-groups?assignee=me");
    await expect.element(screen.getByLabelText("Assignee", { exact: true })).toHaveValue("me");
  });

  test("the Team filter and the My Teams quick filter keep team in the URL", async () => {
    const { router, screen } = await renderAt("/alert-groups");
    const select = screen.getByLabelText("Team", { exact: true });
    await expect.element(screen.getByRole("option", { name: "search" })).toBeInTheDocument();
    await select.selectOptions("search");
    await expect.poll(() => searchOf(router)).toEqual({ team: "TM0000000000SE" });
    const mine = screen.getByRole("button", { name: "My Teams" });
    await expect.element(mine).toHaveAttribute("aria-pressed", "false");
    await mine.click();
    await expect.poll(() => searchOf(router)).toEqual({ team: "mine" });
    expect(router.state.location.searchStr).toBe("?team=mine");
    await expect.element(mine).toHaveAttribute("aria-pressed", "true");
    await expect.element(select).toHaveValue("mine");
    await screen.getByRole("button", { name: "Clear filters" }).click();
    await expect.poll(() => searchOf(router)).toEqual({});
    await expect.element(mine).toHaveAttribute("aria-pressed", "false");
    await select.selectOptions("My Teams");
    await expect.poll(() => searchOf(router)).toEqual({ team: "mine" });
    await select.selectOptions("All");
    await expect.poll(() => searchOf(router)).toEqual({});
  });

  test("a Matcher the server refuses leaves the URL as it was", async () => {
    const { router, screen } = await renderAt("/alert-groups?tab=%22firing%22");
    const field = screen.getByRole("textbox", { name: "Label filters" });
    await field.fill('pod=~"["');
    await userEvent.keyboard("{Enter}");
    await expect
      .element(screen.getByTestId("matcher-error"))
      .toHaveTextContent("The regular expression is not valid: missing ]");
    expect(searchOf(router)).toEqual({ tab: "firing" });
    await expect.element(field).toHaveValue('pod=~"["');
    expect(page.getByTestId("matcher-chip").elements()).toHaveLength(0);
  });
});

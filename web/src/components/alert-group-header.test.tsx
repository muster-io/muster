// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The header of the Alert Group page in a real browser: the next notice from next_notice ("Next ack timeout notice
// at …", "Next Reminder at …", nothing without one) in the user's time zone, and the badge "Unclaimed" exactly while
// the Alert Group is Unclaimed, the badge "Kept back" and its banner exactly while a Maintenance window keeps it back, and
// the Teams with the rule that brought each (a deleted Team marked), in English and Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { AlertGroup, Session } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { formatDateTime } from "../lib/time";
import { alertGroup, alertGroupChain, assignee } from "../test/fixtures/alert-groups";
import { teamRef } from "../test/fixtures/teams";
import { AlertGroupHeader } from "./alert-group-header";

const ZONE = "Europe/Berlin";
const AT = "2026-10-12T14:45:00Z";

function group(extra: Partial<AlertGroup> = {}): AlertGroup {
  return alertGroup({ route: { id: "RT0000000000OP", name: "ops" }, ...extra });
}

const SESSION: SessionRead = {
  session: {
    state: "active",
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the header reads only the user's time zone
    user: { id: "US0000000000ME", name: "Me", time_zone: ZONE } as Session["user"],
    csrf_token: "csrf",
    expires_at: "2026-10-13T09:00:00Z",
    idle_expires_at: "2026-10-13T09:00:00Z",
    docs_version: "latest",
    method: "local",
    permissions: ["routes:read"],
  },
  ended: false,
};

async function renderHeader(g: AlertGroup) {
  const rootRoute = createRootRoute({ component: () => <AlertGroupHeader group={g} /> });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(SESSION_QUERY_KEY, SESSION);
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  await expect.element(page.getByTestId("alert-group-header")).toBeVisible();
}

const nextNotice = () => page.getByTestId("alert-group-next-notice");
const badge = () => page.getByTestId("unclaimed-badge");

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

const IVAN = { id: "SR0000000IVAN", name: "Ivan Petrov", login: "ivan", deactivated: false };

describe("AlertGroupHeader Assignees and chains", () => {
  test("lists the Assignees with their Teams, and one without a Team without parentheses, in English and Russian", async () => {
    await renderHeader(
      group({
        assignees: [assignee("ivan", "devops"), assignee("petr", "payments"), assignee("olga")],
      }),
    );
    const line = page.getByTestId("alert-group-assignees");
    await expect
      .element(line)
      .toHaveTextContent("Assignees: @ivan (devops), @petr (payments), @olga");
    await i18n.changeLanguage("ru");
    await expect
      .element(line)
      .toHaveTextContent("Назначенные: @ivan (devops), @petr (payments), @olga");
  });

  test("shows no line of Assignees while there are none", async () => {
    await renderHeader(group());
    await expect.element(page.getByTestId("alert-group-assignees")).not.toBeInTheDocument();
  });

  test("reads 'Acknowledged by @ivan · Escalation chains stopped' after an acknowledgement, the Owner without a Team", async () => {
    await renderHeader(
      group({
        status: "acknowledged",
        owner: IVAN,
        assignees: [],
        escalation_chains: [alertGroupChain({ state: "stopped", step: null, next_step_at: null })],
      }),
    );
    const owner = page.getByTestId("alert-group-owner");
    await expect
      .element(owner)
      .toHaveTextContent("Acknowledged by @ivan · Escalation chains stopped");
    expect(owner.element().textContent).not.toContain("devops");
    await expect.element(page.getByTestId("alert-group-assignees")).not.toBeInTheDocument();
    await i18n.changeLanguage("ru");
    await expect.element(owner).toHaveTextContent("Подтвердил(а) @ivan · Цепочки остановлены");
  });

  test("keeps 'Owner: …' for an acknowledgement that stopped no chain", async () => {
    await renderHeader(
      group({
        status: "acknowledged",
        owner: IVAN,
        escalation_chains: [alertGroupChain({ state: "ran_out", step: null, next_step_at: null })],
      }),
    );
    await expect
      .element(page.getByTestId("alert-group-owner"))
      .toHaveTextContent("Owner: Ivan Petrov");
  });
});

describe("AlertGroupHeader", () => {
  test("shows the next ack timeout notice in the user's time zone", async () => {
    await renderHeader(group({ next_notice: { kind: "ack_timeout", at: AT } }));
    await expect
      .element(nextNotice())
      .toHaveTextContent(`Next ack timeout notice at ${formatDateTime(AT, ZONE, "en")}`);
    expect(formatDateTime(AT, ZONE, "en")).toContain("16:45");
    // The time left shows on hover.
    expect(nextNotice().element().getAttribute("title")).toMatch(/^In /);
  });

  test("shows the next Reminder", async () => {
    await renderHeader(
      group({ status: "acknowledged", next_notice: { kind: "reminder", at: AT } }),
    );
    await expect
      .element(nextNotice())
      .toHaveTextContent(`Next Reminder at ${formatDateTime(AT, ZONE, "en")}`);
  });

  test("shows no next notice without one", async () => {
    await renderHeader(group());
    expect(nextNotice().query()).toBeNull();
  });

  test("shows the badge Unclaimed only while the Alert Group is Unclaimed", async () => {
    await renderHeader(group({ unclaimed: true }));
    await expect.element(badge()).toHaveTextContent("Unclaimed");
    expect(badge().all()).toHaveLength(1);
  });

  test("shows no badge for an Alert Group that is not Unclaimed", async () => {
    await renderHeader(group({ next_notice: { kind: "ack_timeout", at: AT } }));
    await expect.element(nextNotice()).toBeVisible();
    expect(badge().query()).toBeNull();
  });

  test("shows each Team with the rule that brought it, a deleted Team marked as deleted", async () => {
    const payments = teamRef({ id: "TM0000000000PA", name: "payments", slug: "payments" });
    const search = teamRef({ id: "TM0000000000SE", name: "search", slug: "search" });
    const gone = teamRef({ id: "TM0000000000GO", name: "legacy", slug: "legacy", deleted: true });
    const joined_at = AT;
    await renderHeader(
      group({
        teams: [
          { team: payments, rule: "label", matcher: null, joined_at },
          { team: search, rule: "matcher", matcher: 'namespace=~"checkout|billing"', joined_at },
          { team: gone, rule: "label", matcher: null, joined_at },
        ],
      }),
    );
    const teams = page.getByTestId("alert-group-teams");
    await expect
      .poll(() => teams.element().textContent)
      .toContain("Teams: payments — by the Team label");
    const lines = page
      .getByTestId("team-entry")
      .elements()
      .map((e) => e.textContent);
    expect(lines).toEqual([
      "payments — by the Team label",
      'search — by the matcher namespace=~"checkout|billing"',
      "legacy (deleted) — by the Team label",
    ]);
    await expect
      .element(page.getByRole("link", { name: "payments" }))
      .toHaveAttribute("href", "/teams/TM0000000000PA");
    expect(page.getByRole("link", { name: "legacy" }).elements()).toHaveLength(0);
  });

  test("shows no Teams line for an Alert Group without Teams", async () => {
    await renderHeader(group({}));
    expect(page.getByTestId("alert-group-teams").elements()).toHaveLength(0);
  });

  test("speaks Russian about its Teams", async () => {
    await i18n.changeLanguage("ru");
    await renderHeader(
      group({
        teams: [
          {
            team: teamRef({ name: "payments", slug: "payments", deleted: true }),
            rule: "matcher",
            matcher: 'pod=~"api-.*"',
            joined_at: AT,
          },
        ],
      }),
    );
    await expect
      .element(page.getByTestId("alert-group-teams"))
      .toHaveTextContent('Команды: payments (удалена) — по матчеру pod=~"api-.*"');
  });

  test("speaks Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderHeader(group({ unclaimed: true, next_notice: { kind: "reminder", at: AT } }));
    await expect.element(badge()).toHaveTextContent("Не взята в работу");
    await expect
      .element(nextNotice())
      .toHaveTextContent(`Следующее напоминание: ${formatDateTime(AT, ZONE, "ru")}`);
  });

  test("shows the badge Kept back and the banner naming the window while a Maintenance window keeps it back, in English and Russian", async () => {
    const end = new Date(Date.now() + 30 * 60 * 1000).toISOString();
    await renderHeader(
      group({
        kept_back: true,
        maintenance_windows: [
          {
            id: "MW0000000000AA",
            object: { type: "team", id: "TM0000000000PA", name: "payments" },
            start: new Date().toISOString(),
            end,
          },
        ],
      }),
    );
    const header = page.getByTestId("alert-group-header");
    await expect.element(header.getByTestId("kept-back-badge")).toHaveTextContent("Kept back");
    const banner = header.getByTestId("kept-back-banner");
    await expect
      .poll(() => banner.element().textContent)
      .toMatch(
        /^Kept back by the Maintenance window of payments until .+: nothing is delivered and no Escalation chain runs\.$/,
      );
    // Without teams:read the Team is named without a link.
    expect(banner.getByRole("link").elements()).toHaveLength(0);
    await i18n.changeLanguage("ru");
    await expect.element(header.getByTestId("kept-back-badge")).toHaveTextContent("Удержано");
    await expect
      .poll(() => banner.element().textContent)
      .toMatch(
        /^Удержано окном обслуживания payments до .+: ничего не доставляется, цепочки эскалации не работают\.$/,
      );
  });

  test("shows neither the badge Kept back nor the banner while no window keeps it back", async () => {
    await renderHeader(group({ kept_back: false, maintenance_windows: [] }));
    await expect.element(page.getByTestId("alert-group-number")).toBeVisible();
    expect(page.getByTestId("kept-back-badge").elements()).toHaveLength(0);
    expect(page.getByTestId("kept-back-banner").elements()).toHaveLength(0);
  });

  test("shows the Guide link to the statuses and commands beside the title (C-21.FR-11)", async () => {
    await renderHeader(group({}));
    await expect
      .element(page.getByRole("heading", { level: 1 }))
      .toHaveTextContent(group({}).title);
    const link = page.getByRole("link", {
      name: "Guide: Alert Group statuses and commands (opens in a new tab)",
    });
    await expect.element(link).toHaveTextContent("Guide");
    await expect
      .element(link)
      .toHaveAttribute(
        "href",
        "https://muster-io.github.io/muster/latest/concepts/statuses-and-commands/",
      );
    await expect.element(link).toHaveAttribute("rel", "noopener noreferrer");
    await i18n.changeLanguage("ru");
    await expect
      .element(
        page.getByRole("link", {
          name: "Руководство: Статусы и команды групп алертов (откроется в новой вкладке)",
        }),
      )
      .toHaveTextContent("Руководство");
  });
});

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The notices of the Alert Group page in a real browser. The notice of an Alert Group whose details the retention
// removed (C-09.FR-16, #660) names the Alerts, the Timeline and the delivery state among what was removed, with the
// period in days, in English and in Russian with its plural. The notice of an attached Alert Group (C-37.FR-12) reads
// as its row of reference.md "Banners, warnings and notices" says, links its main Alert Group, and offers "Detach"
// where allowed_commands has it, which detaches it; in English and in Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import type { ReactNode } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { commands, page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { alertGroup, attachedAlertGroup } from "../test/fixtures/alert-groups";
import { AlertGroupNotices, AttachedNotice } from "./alert-group-notices";

let posts: string[] = [];

beforeEach(async () => {
  posts = [];
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    if ((init?.method ?? "GET").toUpperCase() === "POST") {
      posts.push(url.pathname);
    }
    return Promise.resolve(
      new Response(
        JSON.stringify({
          outcome: "done",
          alert_group: attachedAlertGroup({ attached_to: null, allowed_commands: ["attach"] }),
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

async function renderRemoved(days: number) {
  await render(
    <I18nextProvider i18n={i18n}>
      <AlertGroupNotices notices={[{ kind: "details_removed", retention_days: days }]} />
    </I18nextProvider>,
  );
}

async function renderRouted(node: ReactNode) {
  const rootRoute = createRootRoute({ component: () => node });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

/**
 * The English texts of a row of reference.md "Banners, warnings and notices": the quoted texts of the row whose
 * "Where" and "Shown while" cells start as given.
 */
async function referenceTexts(where: string, shownWhile: string): Promise<string[]> {
  const reference = await commands.readFile("../design/prd/l1/reference.md");
  const table = reference.split("## Banners, warnings and notices")[1]?.split("\n## ")[0] ?? "";
  const row = table.split("\n").find((line) => line.startsWith(`| ${where} | ${shownWhile}`));
  expect(row, `the row "${where} | ${shownWhile}" of reference.md`).toBeDefined();
  const text = row?.split(" | ")[2] ?? "";
  return [...text.matchAll(/"([^"]+)"/g)].map((m) => m[1] ?? "");
}

describe("AlertGroupNotices", () => {
  test("says that the Alerts, the Timeline and the delivery state were removed", async () => {
    await renderRemoved(90);
    await expect
      .element(page.getByTestId("notice-details_removed"))
      .toHaveTextContent(
        "Alerts, Timeline and delivery state of this Alert Group were removed after 90 days; only its summary and Notes are kept.",
      );
  });

  test("says it in Russian, with the plural of the period", async () => {
    await i18n.changeLanguage("ru");
    await renderRemoved(91);
    await expect
      .element(page.getByTestId("notice-details_removed"))
      .toHaveTextContent(
        "Алерты, хронология и состояние доставки этой группы удалены через 91 день; остались только сводка и заметки.",
      );
  });
});

describe("AttachedNotice", () => {
  test("shows no notice when an older replica omits attached_to", async () => {
    const group = alertGroup();
    Reflect.deleteProperty(group, "attached_to");
    await renderRouted(
      <div data-testid="page">
        <AttachedNotice group={group} />
      </div>,
    );
    await expect.element(page.getByTestId("page")).toBeInTheDocument();
    expect(page.getByTestId("notice-attached").elements()).toHaveLength(0);
  });

  test("reads as its row of reference.md, links the main Alert Group and detaches it", async () => {
    const [notice, detach] = await referenceTexts(
      "Alert Group page",
      "it is attached to a main Alert Group",
    );
    expect(notice).toBe("This Alert Group is attached to #{M} and follows its status.");
    expect(detach).toBe("Detach");

    await renderRouted(<AttachedNotice group={attachedAlertGroup()} />);
    const shown = page.getByTestId("notice-attached");
    await expect
      .element(shown.getByTestId("notice-attached-text"))
      .toHaveTextContent(notice?.replace("{M}", "1287") ?? "");
    await expect
      .element(shown.getByRole("link", { name: "#1287" }))
      .toHaveAttribute("href", "/alert-groups/AG000000001287");
    const button = shown.getByRole("button", { name: detach ?? "" });
    await expect.element(button).toBeVisible();
    await button.click();
    await vi.waitFor(() => expect(posts).toEqual(["/api/v1/alert-groups/AG000000001288/detach"]));
  });

  test("offers no Detach without it in allowed_commands, and nothing for an Alert Group that is not attached", async () => {
    await renderRouted(
      <div data-testid="page">
        <AttachedNotice group={attachedAlertGroup({ allowed_commands: [] })} />
        <AttachedNotice group={attachedAlertGroup({ id: "AG000000001290", attached_to: null })} />
      </div>,
    );
    await expect.element(page.getByTestId("notice-attached")).toBeVisible();
    expect(page.getByTestId("notice-attached").elements()).toHaveLength(1);
    expect(page.getByRole("button").elements()).toHaveLength(0);
  });

  test("shows why a Detach was refused", async () => {
    vi.mocked(window.fetch).mockImplementation(() =>
      Promise.resolve(
        new Response(
          JSON.stringify({
            type: "https://x/problems/command-refused",
            title: "Refused",
            status: 409,
            code: "not_attached",
          }),
          { status: 409, headers: { "Content-Type": "application/problem+json" } },
        ),
      ),
    );
    await renderRouted(<AttachedNotice group={attachedAlertGroup()} />);
    await page.getByRole("button", { name: "Detach" }).click();
    await expect
      .element(page.getByTestId("command-refusal"))
      .toHaveTextContent("This Alert Group is not attached.");
  });

  test("speaks Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderRouted(<AttachedNotice group={attachedAlertGroup()} />);
    await expect
      .element(page.getByTestId("notice-attached-text"))
      .toHaveTextContent("Эта группа алертов присоединена к #1287 и следует её статусу.");
    await expect.element(page.getByRole("button", { name: "Отсоединить" })).toBeVisible();
  });
});

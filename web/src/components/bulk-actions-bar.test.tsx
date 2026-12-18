// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The bulk bar in a real browser, against a stubbed API: each Command only with its Permission, more than
// alert_group.bulk_max selected disables them all with the reason, a bulk Acknowledge sends the selection and lists
// each Alert Group's outcome, an Owner's name for a skipped one and the main Alert Group of an attached one it refused,
// a bulk Snooze sends a Snooze preset with the user's time zone, and "Attach to #…" attaches the selection to the main
// Alert Group chosen in its dialog with an outcome for each (C-37.FR-13).

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { AlertGroup, BulkCommandItem, Permission, Session } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { BULK_MAX } from "../lib/commands";
import { alertGroup, attachedAlertGroup } from "../test/fixtures/alert-groups";
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { BulkActionsBar } from "./bulk-actions-bar";

let sent: unknown[] = [];

/** What a read answers, by its URL; undefined leaves it to the bulk result below, as a read the test ignores. */
let reads: (url: URL) => unknown;

/** The results of the next bulk command. */
let results: BulkCommandItem[] = [];

const ZONE = "Europe/Berlin";

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

beforeEach(async () => {
  sent = [];
  reads = () => undefined;
  results = [
    { alert_group_id: "AG0000000000A1", number: 1, outcome: "done" },
    {
      alert_group_id: "AG0000000000A2",
      number: 2,
      outcome: "skipped",
      code: "owned_by_other",
      message: "skipped: owned by Alice",
    },
  ];
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    // The Snooze dialog reads the Organization's settings and the ends of the Snooze presets.
    if (url.pathname === "/api/v1/organization") {
      return Promise.resolve(
        json({ time_zone: "UTC", workday_start: "09:00", week_start: "monday" }),
      );
    }
    if (url.pathname === "/api/v1/snooze-presets") {
      return Promise.resolve(
        json({
          time_zone: ZONE,
          workday_start: "09:00",
          week_start: "monday",
          items: [
            { preset: "tomorrow", until: "2026-10-20T07:00:00Z" },
            { preset: "week_start", until: "2026-10-26T08:00:00Z" },
          ],
        }),
      );
    }
    // The bar reads a skipped or attached Alert Group again, and the dialog of Attach searches the list; only the
    // command is a request with a body.
    if (typeof init?.body === "string") {
      sent.push(JSON.parse(init.body));
    } else {
      const read = reads(url);
      if (read !== undefined) {
        return Promise.resolve(json(read));
      }
    }
    return Promise.resolve(
      new Response(JSON.stringify({ results }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
  });
});

afterEach(() => {
  vi.restoreAllMocks();
});

async function renderBar(
  ids: string[],
  permissions: Permission[],
  rows?: ReadonlyMap<string, AlertGroup>,
) {
  const queryClient = new QueryClient();
  const read: SessionRead = {
    session: {
      state: "active",
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the bar reads only the Permissions and the time zone
      user: { id: "US0000000000ME", time_zone: ZONE } as Session["user"],
      csrf_token: "csrf",
      expires_at: "2026-10-08T09:00:00Z",
      idle_expires_at: "2026-10-08T09:00:00Z",
      docs_version: "latest",
      method: "local",
      permissions,
    },
    ended: false,
  };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  const done = vi.fn();
  const screen = await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <BulkActionsBar
          ids={ids}
          owners={new Map([["AG0000000000A2", "Alice"]])}
          rows={rows}
          allShown={false}
          onToggleAllShown={() => {}}
          onClear={() => {}}
          onDone={done}
        />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { done, screen };
}

const ALL: Permission[] = [
  "alert-groups:acknowledge",
  "alert-groups:resolve",
  "alert-groups:snooze",
];

describe("BulkActionsBar", () => {
  test("offers each Command only with its Permission", async () => {
    await renderBar(["AG0000000000A1"], ["alert-groups:resolve"]);
    const group = page.getByRole("group", { name: "Commands for the selected Alert Groups" });
    await expect.element(group).toBeVisible();
    expect(
      group
        .getByRole("button")
        .elements()
        .map((b) => b.textContent),
    ).toEqual(["Resolve"]);
  });

  test("more than the limit disables every Command and says why", async () => {
    const ids = Array.from({ length: BULK_MAX + 1 }, (_, i) => `AG${String(i).padStart(12, "0")}`);
    await renderBar(ids, ALL);
    await expect.element(page.getByTestId("bulk-count")).toHaveTextContent("101 selected");
    await expect
      .element(page.getByTestId("bulk-too-many"))
      .toHaveTextContent("Select at most 100 Alert Groups.");
    for (const name of ["Acknowledge", "Resolve", "Snooze", "Unsnooze"]) {
      await expect.element(page.getByRole("button", { name, exact: true })).toBeDisabled();
    }
  });

  test("a bulk Acknowledge sends the selection and lists every outcome", async () => {
    const { done } = await renderBar(["AG0000000000A1", "AG0000000000A2"], ALL);
    await page.getByRole("button", { name: "Acknowledge", exact: true }).click();
    const result = page.getByRole("dialog", { name: "Result: Acknowledge" });
    await expect.element(result).toBeVisible();
    expect(
      result
        .getByTestId("bulk-result-item")
        .elements()
        .map((e) => e.textContent),
    ).toEqual(["#1: done", "#2: skipped: owned by Alice"]);
    expect(sent).toEqual([
      { command: "acknowledge", alert_group_ids: ["AG0000000000A1", "AG0000000000A2"] },
    ]);
    expect(done).toHaveBeenCalledWith(["AG0000000000A1", "AG0000000000A2"]);
  });

  test("a bulk Snooze sends the chosen Snooze preset with the user's time zone", async () => {
    const { done } = await renderBar(["AG0000000000A1", "AG0000000000A2"], ALL);
    await page.getByRole("button", { name: "Snooze", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Snooze 2 Alert Groups" });
    await expect
      .element(dialog.getByTestId("snooze-preset-end-week_start"))
      .toHaveTextContent("Ends Oct 26, 2026, 09:00");
    await dialog.getByTestId("snooze-choice-week_start").click();
    await expect
      .element(dialog.getByRole("radio", { name: "Until Monday 09:00", exact: true }))
      .toBeChecked();
    await dialog.getByRole("button", { name: "Snooze", exact: true }).click();
    await expect.element(page.getByRole("dialog", { name: "Result: Snooze" })).toBeVisible();
    expect(sent).toEqual([
      {
        command: "snooze",
        alert_group_ids: ["AG0000000000A1", "AG0000000000A2"],
        snooze: { preset: "week_start", time_zone: ZONE },
      },
    ]);
    expect(done).toHaveBeenCalledWith(["AG0000000000A1", "AG0000000000A2"]);
  });
});

describe("BulkActionsBar Attach (C-37.FR-13)", () => {
  const MAIN = alertGroup({
    id: "AG000000001287",
    number: 1287,
    title: "PostgresPrimaryDown",
    route: { id: "RT00000000DATA", name: "databases" },
  });
  const ONE = alertGroup({ id: "AG0000000000A1", number: 1291, title: "CartErrors" });
  const TWO = alertGroup({
    id: "AG0000000000A2",
    number: 1292,
    title: "CheckoutSlow",
    severity_level: "critical",
    urgent: true,
  });

  test("offers Attach to #… with alert-groups:attach alone, and a Viewer no Command", async () => {
    const { screen } = await renderBar(["AG0000000000A1"], ["alert-groups:attach"]);
    const group = page.getByRole("group", { name: "Commands for the selected Alert Groups" });
    await expect.element(group).toBeVisible();
    expect(
      group
        .getByRole("button")
        .elements()
        .map((b) => b.textContent),
    ).toEqual(["Attach to #…"]);
    await screen.unmount();
    await renderBar(["AG0000000000A1"], []);
    await expect
      .element(page.getByRole("group", { name: "Commands for the selected Alert Groups" }))
      .toBeInTheDocument();
    expect(
      page
        .getByRole("group", { name: "Commands for the selected Alert Groups" })
        .getByRole("button")
        .elements(),
    ).toHaveLength(0);
  });

  test("reads the chosen target once when it became attached before a bulk command", async () => {
    let lookups = 0;
    reads = (url) => {
      if (url.pathname === "/api/v1/alert-groups") {
        return { items: [MAIN], next_cursor: null };
      }
      if (url.pathname.endsWith("/" + MAIN.id)) {
        lookups += 1;
        return { ...MAIN, attached_to: { id: "AG000000001299", number: 1299 } };
      }
      return undefined;
    };
    results = [ONE, TWO].map((g) => ({
      alert_group_id: g.id,
      number: g.number,
      outcome: "refused",
      code: "main_is_attached",
      message: "attached",
    }));
    await renderBar(
      [ONE.id, TWO.id],
      ["alert-groups:attach"],
      new Map([
        [ONE.id, ONE],
        [TWO.id, TWO],
      ]),
    );
    await page.getByRole("button", { name: "Attach to #…" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
    await dialog.getByRole("button", { name: "Attach", exact: true }).click();
    const items = page.getByTestId("bulk-result-item");
    await expect
      .element(items.first())
      .toHaveTextContent(
        "#1291: That Alert Group is attached itself: attach to its main Alert Group #1299 instead.",
      );
    await i18n.changeLanguage("ru");
    await expect
      .element(items.last())
      .toHaveTextContent(
        "#1292: Та группа алертов сама присоединена: присоедините к её основной группе #1299.",
      );
    expect(lookups).toBe(1);
  });

  test("keeps the selection when an upgrade blocks the whole bulk Attach", async () => {
    vi.mocked(window.fetch).mockImplementation((_input, init) => {
      if (typeof init?.body === "string") {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              type: "https://x/problems/conflict",
              title: "Conflict",
              status: 409,
              code: "attachment_upgrade_in_progress",
            }),
            { status: 409, headers: { "Content-Type": "application/problem+json" } },
          ),
        );
      }
      return Promise.resolve(json({ items: [MAIN], next_cursor: null }));
    });
    const { done } = await renderBar(
      [ONE.id, TWO.id],
      ["alert-groups:attach"],
      new Map([
        [ONE.id, ONE],
        [TWO.id, TWO],
      ]),
    );
    await page.getByRole("button", { name: "Attach to #…" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
    await dialog.getByRole("button", { name: "Attach", exact: true }).click();
    await expect
      .element(dialog.getByRole("alert"))
      .toHaveTextContent(
        "Muster is being upgraded. Try attaching again two minutes after the upgrade finishes.",
      );
    expect(done).not.toHaveBeenCalled();
    await expect
      .element(dialog.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }))
      .toBeChecked();
  });

  test("attaches the selection to the chosen main Alert Group, each with its own outcome", async () => {
    reads = (url) =>
      url.pathname === "/api/v1/alert-groups"
        ? { items: [MAIN, ONE], next_cursor: null }
        : undefined;
    results = [
      { alert_group_id: ONE.id, number: 1291, outcome: "done" },
      {
        alert_group_id: TWO.id,
        number: 1292,
        outcome: "refused",
        code: "already_resolved",
        message: "already resolved",
      },
    ];
    const { done } = await renderBar(
      [ONE.id, TWO.id],
      ["alert-groups:attach"],
      new Map([
        [ONE.id, ONE],
        [TWO.id, TWO],
      ]),
    );
    await page.getByRole("button", { name: "Attach to #…" }).click();
    const dialog = page.getByRole("dialog", {
      name: "Attach 2 Alert Groups to the main Alert Group",
    });
    await expect.element(dialog.getByLabelText("Number or title")).toBeVisible();
    // The selected ones are never offered.
    await expect
      .element(dialog.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }))
      .toBeVisible();
    expect(dialog.getByRole("radio").elements()).toHaveLength(1);
    await dialog.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
    await expect
      .element(dialog.getByTestId("attach-preview-status"))
      .toHaveTextContent("2 Alert Groups take the status of #1287: Firing.");
    await expect
      .element(dialog.getByTestId("attach-critical-warning"))
      .toHaveTextContent(
        "#1292 is critical and #1287 is not: its Escalation chains for critical stop.",
      );
    await dialog.getByRole("button", { name: "Attach", exact: true }).click();
    const result = page.getByRole("dialog", { name: "Result: Attach to #1287" });
    await expect.element(result).toBeVisible();
    expect(
      result
        .getByTestId("bulk-result-item")
        .elements()
        .map((e) => e.textContent),
    ).toEqual(["#1291: done", "#1292: This Alert Group is already resolved."]);
    expect(sent).toEqual([
      { command: "attach", alert_group_ids: [ONE.id, TWO.id], main_alert_group_id: MAIN.id },
    ]);
    expect(done).toHaveBeenCalledWith([ONE.id, TWO.id]);
  });

  test("a bulk Acknowledge names the main Alert Group of an attached one it refused, in English and Russian", async () => {
    const attached = attachedAlertGroup({ id: "AG0000000000A2", number: 1288 });
    reads = (url) =>
      url.pathname === `/api/v1/alert-groups/${attached.id}` ? attached : undefined;
    results = [
      { alert_group_id: "AG0000000000A1", number: 1291, outcome: "done" },
      {
        alert_group_id: attached.id,
        number: 1288,
        outcome: "refused",
        code: "alert_group_attached",
        message: "#1288 follows #1287; act on #1287, or detach it first",
      },
    ];
    await renderBar(["AG0000000000A1", attached.id], ALL);
    await page.getByRole("button", { name: "Acknowledge", exact: true }).click();
    const result = page.getByRole("dialog", { name: "Result: Acknowledge" });
    await expect.element(result).toBeVisible();
    expect(
      result
        .getByTestId("bulk-result-item")
        .elements()
        .map((e) => e.textContent),
    ).toEqual([
      "#1291: done",
      "#1288: This Alert Group follows #1287; act on #1287, or detach it first.",
    ]);
    await i18n.changeLanguage("ru");
    // The dialog's name is Russian now too.
    await expect
      .element(page.getByTestId("bulk-result").getByTestId("bulk-result-item").nth(1))
      .toHaveTextContent(
        "#1288: Эта группа алертов следует за #1287; действуйте в #1287 или сначала отсоедините её.",
      );
  });
});

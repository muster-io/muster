// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Command buttons in a real browser, against a stubbed API: exactly the buttons of each allowed_commands set and
// none for a Viewer, the Takeover wording, "Still on it" for the Owner while a Reminder waits, the newer Alert Group's
// link in place of Unresolve, the refusal messages of a 409 (a race of Unresolve included, with its link) and of a 403,
// one request for a double press, the "…" menu of a list row, and the Russian texts.

import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import type { ReactNode } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import {
  getAlertGroup,
  getGetAlertGroupQueryKey,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import type { AlertGroup, CommandName, Problem, Session } from "../api/gen/model";
import i18n from "../i18n";
import { ApiError, SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { bulkItemText, buttonCommands, refusalText } from "../lib/commands";
import { alertGroup } from "../test/fixtures/alert-groups";
// The dialogs and the menu are laid out by their classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { CommandButtons, CommandMenu, commandLabel } from "./command-buttons";

const ME = "US0000000000ME";
const ALICE = { id: "US0000000000AL", name: "Alice", deactivated: false };

function group(
  status: AlertGroup["status"],
  allowed: CommandName[],
  extra: Partial<AlertGroup> = {},
) {
  return alertGroup({
    id: "AG0000000000AA",
    number: 412,
    status,
    route: { id: "RT0000000000OP", name: "ops" },
    started_at: "2026-10-07T09:00:00Z",
    last_changed_at: "2026-10-07T09:00:00Z",
    allowed_commands: allowed,
    ...extra,
  });
}

interface Answer {
  status: number;
  body: unknown;
}

let requests: { method: string; path: string; body: string }[] = [];
let answer: (path: string) => Answer | Promise<Answer>;

function json({ status, body }: Answer): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": status < 300 ? "application/json" : "application/problem+json" },
  });
}

beforeEach(async () => {
  requests = [];
  answer = () => ({ status: 200, body: {} });
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation(async (input, init) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    const method = (init?.method ?? "GET").toUpperCase();
    if (url.pathname === "/api/v1/routes/RT0000000000OP") {
      return json({
        status: 200,
        body: { id: "RT0000000000OP", policy: { snooze_durations_seconds: [3600, 14400, 86400] } },
      });
    }
    // The Snooze dialog labels its presets from the Organization's settings; their ends cannot be read here.
    if (url.pathname === "/api/v1/organization") {
      return json({
        status: 200,
        body: { time_zone: "UTC", workday_start: "09:00", week_start: "monday" },
      });
    }
    if (url.pathname === "/api/v1/snooze-presets") {
      return json({ status: 503, body: { code: "unavailable" } });
    }
    requests.push({
      method,
      path: url.pathname,
      body: typeof init?.body === "string" ? init.body : "",
    });
    return json(await answer(url.pathname));
  });
});

afterEach(() => {
  vi.restoreAllMocks();
});

const SESSION: SessionRead = {
  session: {
    state: "active",
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the buttons read only the user's id
    user: { id: ME, name: "Me" } as Session["user"],
    csrf_token: "csrf",
    expires_at: "2026-10-08T09:00:00Z",
    idle_expires_at: "2026-10-08T09:00:00Z",
    docs_version: "latest",
    method: "local",
    permissions: ["routes:read"],
  },
  ended: false,
};

async function renderWith(node: ReactNode) {
  const rootRoute = createRootRoute({ component: () => node });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(SESSION_QUERY_KEY, SESSION);
  const screen = await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { screen, queryClient };
}

const bar = () => page.getByTestId("command-buttons");

/** The buttons of an Alert Group as the page reads it, so that a refusal's read of it reaches them. */
function LivePage({ initial }: { initial: AlertGroup }) {
  const query = useQuery({
    queryKey: getGetAlertGroupQueryKey(initial.id),
    queryFn: () => Promise.resolve(initial),
    initialData: initial,
    staleTime: Number.POSITIVE_INFINITY,
  });
  return <CommandButtons group={query.data} />;
}

/** The buttons of an Alert Group the page reads from the API, as the Alert Group page does. */
function ReadPage({ initial }: { initial: AlertGroup }) {
  const query = useQuery({
    queryKey: getGetAlertGroupQueryKey(initial.id),
    queryFn: ({ signal }) => getAlertGroup(initial.id, { signal }),
    initialData: initial,
    staleTime: Number.POSITIVE_INFINITY,
  });
  return <CommandButtons group={query.data} />;
}

/** The last Command sent; a refusal also reads the Alert Group again. */
function posted() {
  return requests.filter((r) => r.method === "POST").at(-1);
}

function ignore(): void {}

/** A promise and the function that resolves it. */
function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void } {
  let resolve: (value: T) => void = ignore;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function refused(code: string, extra: Partial<Problem> = {}): ApiError {
  return new ApiError(409, { code, ...extra }, undefined);
}

async function buttonTexts(): Promise<string[]> {
  await expect.element(bar()).toBeVisible();
  return [...bar().element().querySelectorAll("button")].map((b) => b.textContent ?? "");
}

function refusal(code: string, extra: Record<string, unknown> = {}): Answer {
  return {
    status: 409,
    body: {
      type: "https://x/problems/command-refused",
      title: "Refused",
      status: 409,
      code,
      ...extra,
    },
  };
}

describe("CommandButtons", () => {
  test("offers exactly the Commands of allowed_commands, in their order", async () => {
    const cases: [AlertGroup, string[]][] = [
      [
        group("firing", ["acknowledge", "resolve", "snooze", "add_note"]),
        ["Acknowledge", "Resolve", "Snooze"],
      ],
      [
        group("acknowledged", ["unacknowledge", "resolve", "snooze", "add_note"], {
          owner: { id: ME, name: "Me", deactivated: false },
        }),
        ["Unacknowledge", "Resolve", "Snooze"],
      ],
      [
        group("snoozed", ["acknowledge", "resolve", "snooze", "unsnooze", "add_note"]),
        ["Acknowledge", "Resolve", "Snooze", "Unsnooze"],
      ],
      [group("resolved", ["unresolve", "add_note"]), ["Unresolve"]],
      [
        group("acknowledged", ["still_on_it", "unacknowledge", "resolve", "snooze", "add_note"], {
          owner: { id: ME, name: "Me", deactivated: false },
        }),
        ["Still on it", "Unacknowledge", "Resolve", "Snooze"],
      ],
    ];
    for (const [g, expected] of cases) {
      const { screen } = await renderWith(<CommandButtons group={g} />);
      expect(await buttonTexts(), g.status).toEqual(expected);
      await screen.unmount();
    }
  });

  test("a Viewer, with no allowed Commands, sees no buttons", async () => {
    await renderWith(
      <div data-testid="page">
        <CommandButtons group={group("firing", [])} />
      </div>,
    );
    await expect.element(page.getByTestId("page")).toBeInTheDocument();
    expect(page.getByTestId("command-buttons").query()).toBeNull();
    expect(document.querySelectorAll("button")).toHaveLength(0);
  });

  test("never offers a Command that allowed_commands leaves out, whatever the status", () => {
    expect(buttonCommands(group("resolved", ["add_note"]))).toEqual([]);
    expect(buttonCommands(group("firing", ["still_on_it", "add_note"]))).toEqual(["still_on_it"]);
    expect(buttonCommands(group("acknowledged", ["unacknowledge", "resolve"]))).toEqual([
      "unacknowledge",
      "resolve",
    ]);
  });

  test("Acknowledge of another user's Alert Group reads Take over and is sent at once", async () => {
    const g = group("acknowledged", ["acknowledge", "unacknowledge", "resolve", "snooze"], {
      owner: ALICE,
    });
    answer = () => ({
      status: 200,
      body: {
        outcome: "done",
        alert_group: { ...g, owner: { id: ME, name: "Me", deactivated: false } },
      },
    });
    await renderWith(<CommandButtons group={g} />);
    const takeOver = page.getByRole("button", { name: "Take over from Alice" });
    await expect.element(takeOver).toBeVisible();
    await takeOver.click();
    await vi.waitFor(() => expect(requests).toHaveLength(1));
    expect(requests[0]).toMatchObject({
      method: "POST",
      path: "/api/v1/alert-groups/AG0000000000AA/acknowledge",
    });
    expect(page.getByRole("dialog").query()).toBeNull();
    expect(commandLabel(i18n.t, "acknowledge", ALICE, ALICE.id)).toBe("Acknowledge");
    expect(commandLabel(i18n.t, "acknowledge", { ...ALICE, deactivated: true }, ME)).toBe(
      "Take over from Alice (deactivated)",
    );
  });

  test("Still on it answers the Reminder at once and goes away with the answer", async () => {
    const me = { id: ME, name: "Me", deactivated: false };
    const before = group("acknowledged", ["still_on_it", "unacknowledge", "resolve", "add_note"], {
      owner: me,
    });
    const after = {
      ...before,
      last_changed_at: "2026-10-07T13:00:00Z",
      allowed_commands: ["unacknowledge", "resolve", "add_note"],
    };
    answer = (path) =>
      path.endsWith("/still-on-it")
        ? { status: 200, body: { outcome: "done", alert_group: after } }
        : { status: 200, body: after };
    await renderWith(<ReadPage initial={before} />);
    const still = page.getByRole("button", { name: "Still on it" });
    await expect.element(still).toBeVisible();
    await still.click();
    await vi.waitFor(() => expect(posted()).toBeDefined());
    expect(posted()?.path).toBe("/api/v1/alert-groups/AG0000000000AA/still-on-it");
    expect(page.getByRole("dialog").query()).toBeNull();
    await vi.waitFor(() =>
      expect(page.getByRole("button", { name: "Still on it" }).query()).toBeNull(),
    );
    expect(await buttonTexts()).toEqual(["Unacknowledge", "Resolve"]);
  });

  test("a refused Still on it says why", async () => {
    const before = group("acknowledged", ["still_on_it", "unacknowledge"], {
      owner: { id: ME, name: "Me", deactivated: false },
    });
    for (const [code, text] of [
      ["not_owner", "Only the Owner can answer a Reminder."],
      ["no_reminder_pending", "There is no Reminder to answer."],
    ] as const) {
      answer = (path) =>
        path.endsWith("/still-on-it") ? refusal(code) : { status: 200, body: before };
      const { screen } = await renderWith(<CommandButtons group={before} />);
      await page.getByRole("button", { name: "Still on it" }).click();
      await expect.element(page.getByTestId("command-refusal")).toHaveTextContent(text);
      await screen.unmount();
    }
  });

  test("a double press sends one request while the first is under way", async () => {
    const g = group("firing", ["acknowledge", "resolve", "snooze"]);
    const held = deferred<Answer>();
    const release = () => held.resolve({ status: 200, body: { outcome: "done", alert_group: g } });
    answer = () => held.promise;
    await renderWith(<CommandButtons group={g} />);
    const ack = page.getByRole("button", { name: "Acknowledge" });
    await ack.click();
    await expect.element(ack).toBeDisabled();
    await expect.element(page.getByRole("button", { name: "Resolve" })).toBeDisabled();
    await userEvent.click(ack.element(), { force: true });
    expect(requests).toHaveLength(1);
    release();
    await expect.element(ack).toBeEnabled();
    expect(requests).toHaveLength(1);
  });

  test("a newer open Alert Group is a link in place of Unresolve", async () => {
    await renderWith(
      <CommandButtons
        group={group("resolved", ["add_note"], {
          notices: [
            {
              kind: "newer_alert_group_exists",
              related_alert_group: { id: "AG0000000000BB", number: 415 },
            },
          ],
        })}
      />,
    );
    const link = page.getByRole("link", { name: "A newer Alert Group exists: #415" });
    await expect.element(link).toBeVisible();
    expect(link.element().getAttribute("href")).toBe("/alert-groups/AG0000000000BB");
    expect(page.getByRole("button", { name: "Unresolve" }).query()).toBeNull();
  });

  test("an Unresolve refused in a race shows the newer Alert Group with its link", async () => {
    answer = () =>
      refusal("newer_alert_group_exists", {
        related_alert_group: { id: "AG0000000000BB", number: 415 },
      });
    await renderWith(<CommandButtons group={group("resolved", ["unresolve", "add_note"])} />);
    await page.getByRole("button", { name: "Unresolve" }).click();
    const dialog = page.getByRole("dialog");
    await expect
      .element(dialog.getByText("Bring this Alert Group back as firing without an Owner?"))
      .toBeVisible();
    await dialog.getByRole("button", { name: "Unresolve" }).click();
    const message = dialog.getByTestId("command-refusal");
    await expect.element(message).toHaveTextContent("A newer open Alert Group #415 exists.");
    expect(message.getByRole("link", { name: "#415" }).element().getAttribute("href")).toBe(
      "/alert-groups/AG0000000000BB",
    );
    expect(posted()?.path).toBe("/api/v1/alert-groups/AG0000000000AA/unresolve");
  });

  test("a refusal stays in its dialog when the Alert Group, read again, offers no Command", async () => {
    const before = group("resolved", ["unresolve", "add_note"]);
    answer = (path) =>
      path.endsWith("/unresolve")
        ? refusal("resolved_automatically")
        : { status: 200, body: { ...before, allowed_commands: ["add_note"] } };
    await renderWith(<LivePage initial={before} />);
    await page.getByRole("button", { name: "Unresolve", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Unresolve #412" });
    await dialog.getByRole("button", { name: "Unresolve", exact: true }).click();
    await vi.waitFor(() => expect(requests.some((r) => r.method === "GET")).toBe(true));
    await expect
      .element(dialog.getByTestId("command-refusal"))
      .toHaveTextContent(
        "Muster resolved this Alert Group automatically; it reopens by itself when an alert returns.",
      );
    await expect.element(page.getByTestId("command-buttons")).toBeInTheDocument();
    expect(page.getByTestId("command-buttons").getByRole("button").elements()).toHaveLength(0);
  });

  test("shows the message of every refusal code and of a 403", () => {
    const cases: [ApiError, string][] = [
      [refused("already_resolved"), "This Alert Group is already resolved."],
      [refused("not_acknowledged"), "This Alert Group is not acknowledged."],
      [refused("not_snoozed"), "This Alert Group is not snoozed."],
      [refused("all_alerts_resolved"), "All alerts of this Alert Group have already resolved."],
      [
        refused("resolved_automatically"),
        "Muster resolved this Alert Group automatically; it reopens by itself when an alert returns.",
      ],
      [
        refused("newer_alert_group_exists", {
          related_alert_group: { id: "AG0000000000BB", number: 415 },
        }),
        "A newer open Alert Group #415 exists.",
      ],
      [refused("owner_must_be_user"), "A Service account cannot be an Owner."],
      [refused("not_owner"), "Only the Owner can answer a Reminder."],
      [refused("no_reminder_pending"), "There is no Reminder to answer."],
      [
        refused("alert_group_attached", {
          related_alert_group: { id: "AG000000001287", number: 1287 },
        }),
        "This Alert Group follows #1287; act on #1287, or detach it first.",
      ],
      [
        refused("alert_group_attached"),
        "This Alert Group follows its main Alert Group; act on that one, or detach it first.",
      ],
      [refused("attach_to_itself"), "An Alert Group cannot be attached to itself."],
      [refused("already_attached"), "This Alert Group is attached already; detach it first."],
      [
        refused("has_attached_alert_groups"),
        "Other Alert Groups are attached to this one, so it cannot be attached itself.",
      ],
      [refused("main_resolved"), "The main Alert Group is resolved."],
      [
        refused("main_is_attached", {
          related_alert_group: { id: "AG000000001287", number: 1287 },
        }),
        "That Alert Group is attached itself: attach to its main Alert Group #1287 instead.",
      ],
      [
        refused("attach_limit_reached"),
        "The main Alert Group has 100 attached Alert Groups already, the most it may have.",
      ],
      [refused("not_attached"), "This Alert Group is not attached."],
      [new ApiError(403, {}, undefined), "You are not permitted to do this."],
    ];
    for (const [err, text] of cases) {
      expect(refusalText(i18n.t, err)).toBe(text);
    }
  });

  test("a refused Resolve shows its message in the dialog, which stays open", async () => {
    answer = () => refusal("already_resolved");
    await renderWith(<CommandButtons group={group("firing", ["acknowledge", "resolve"])} />);
    await page.getByRole("button", { name: "Resolve" }).click();
    const dialog = page.getByRole("dialog", { name: "Resolve #412" });
    await dialog.getByLabelText("Add a note (optional)").fill("Rolled back the deploy.");
    await dialog.getByRole("button", { name: "Resolve" }).click();
    await expect
      .element(dialog.getByTestId("command-refusal"))
      .toHaveTextContent("This Alert Group is already resolved.");
    expect(JSON.parse(posted()?.body ?? "{}")).toEqual({ note: "Rolled back the deploy." });
  });

  test("Resolve without a Note sends an empty request and closes the dialog", async () => {
    const g = group("firing", ["acknowledge", "resolve"]);
    answer = () => ({
      status: 200,
      body: {
        outcome: "done",
        alert_group: { ...g, status: "resolved", allowed_commands: ["unresolve"] },
      },
    });
    await renderWith(<CommandButtons group={g} />);
    await page.getByRole("button", { name: "Resolve" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Resolve" }).click();
    await vi.waitFor(() => expect(page.getByRole("dialog").query()).toBeNull());
    expect(JSON.parse(posted()?.body ?? "")).toEqual({});
  });

  test("Snooze offers the Route's durations and sends the chosen end", async () => {
    const g = group("firing", ["snooze"]);
    answer = () => ({ status: 200, body: { outcome: "done", alert_group: g } });
    await renderWith(<CommandButtons group={g} />);
    await page.getByRole("button", { name: "Snooze" }).click();
    const dialog = page.getByRole("dialog", { name: "Snooze #412" });
    for (const name of [
      "1 h",
      "4 h",
      "24 h",
      "Until tomorrow 09:00",
      "Until Monday 09:00",
      "Until",
      "No end",
    ]) {
      await expect.element(dialog.getByRole("radio", { name, exact: true })).toBeInTheDocument();
    }
    await dialog.getByText("4 h", { exact: true }).click();
    const before = Date.now();
    await dialog.getByRole("button", { name: "Snooze" }).click();
    await vi.waitFor(() => expect(posted()?.path).toMatch(/\/snooze$/));
    const sent: unknown = JSON.parse(posted()?.body ?? "{}");
    const until = typeof sent === "object" && sent !== null && "until" in sent ? sent.until : "";
    const ahead = Date.parse(typeof until === "string" ? until : "") - before;
    expect(ahead).toBeGreaterThanOrEqual(4 * 3600 * 1000 - 1000);
    expect(ahead).toBeLessThan(4 * 3600 * 1000 + 60_000);
  });

  test("speaks Russian, with the Takeover", async () => {
    await i18n.changeLanguage("ru");
    await renderWith(
      <CommandButtons
        group={group("acknowledged", ["acknowledge", "unacknowledge", "resolve", "snooze"], {
          owner: ALICE,
        })}
      />,
    );
    expect(await buttonTexts()).toEqual([
      "Перехватить у владельца Alice",
      "Снять подтверждение",
      "Закрыть",
      "Отложить",
    ]);
  });

  test("speaks Russian, with Still on it and its refusals", async () => {
    await i18n.changeLanguage("ru");
    await renderWith(
      <CommandButtons
        group={group("acknowledged", ["still_on_it", "unacknowledge"], {
          owner: { id: ME, name: "Me", deactivated: false },
        })}
      />,
    );
    expect(await buttonTexts()).toEqual(["Ещё работаю", "Снять подтверждение"]);
    expect(refusalText(i18n.t, refused("not_owner"))).toBe(
      "Ответить на напоминание может только владелец.",
    );
    expect(refusalText(i18n.t, refused("no_reminder_pending"))).toBe(
      "Напоминания, на которое нужно ответить, нет.",
    );
  });
});

describe("CommandButtons of Attach and Detach", () => {
  const MAIN = alertGroup({
    id: "AG000000001287",
    number: 1287,
    title: "PostgresPrimaryDown",
    route: { id: "RT00000000DATA", name: "databases" },
  });
  const OTHER = alertGroup({ id: "AG000000001286", number: 1286, title: "PostgresReplicaLag" });

  test("offers Attach to #… by allowed_commands, opens its dialog and sends the chosen main Alert Group", async () => {
    const g = group("firing", ["acknowledge", "resolve", "snooze", "add_note", "attach"], {
      number: 1288,
    });
    answer = (path) =>
      path === "/api/v1/alert-groups"
        ? { status: 200, body: { items: [MAIN], next_cursor: null } }
        : {
            status: 200,
            body: {
              outcome: "done",
              alert_group: {
                ...g,
                attached_to: { id: MAIN.id, number: 1287, title: MAIN.title },
                allowed_commands: ["add_note", "detach"],
              },
            },
          };
    await renderWith(<CommandButtons group={g} />);
    expect(await buttonTexts()).toEqual(["Acknowledge", "Resolve", "Snooze", "Attach to #…"]);
    const attach = page.getByRole("button", { name: "Attach to #…" });
    await expect.element(attach).toHaveAttribute("aria-haspopup", "dialog");
    await attach.click();
    const dialog = page.getByRole("dialog", { name: "Attach #1288 to the main Alert Group" });
    await dialog.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
    await dialog.getByRole("button", { name: "Attach", exact: true }).click();
    await vi.waitFor(() => expect(page.getByRole("dialog").query()).toBeNull());
    expect(posted()?.path).toBe("/api/v1/alert-groups/AG0000000000AA/attach");
    expect(JSON.parse(posted()?.body ?? "{}")).toEqual({ main_alert_group_id: MAIN.id });
  });

  test("keeps a pending Attach open on Escape and accepts a retry after a conflict", async () => {
    const held = deferred<Answer>();
    let attempts = 0;
    answer = (path) => {
      if (path === "/api/v1/alert-groups") {
        return { status: 200, body: { items: [OTHER], next_cursor: null } };
      }
      if (!path.endsWith("/attach")) {
        return { status: 200, body: OTHER };
      }
      attempts += 1;
      return held.promise;
    };
    await renderWith(<CommandButtons group={group("firing", ["attach"], { number: 1291 })} />);
    await page.getByRole("button", { name: "Attach to #…" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("radio", { name: /#1286 PostgresReplicaLag/ }).click();
    const submit = dialog.getByRole("button", { name: "Attach", exact: true });
    await submit.click();
    try {
      await expect.element(submit).toBeDisabled();
      await userEvent.keyboard("{Escape}");
      await expect.element(dialog).toBeVisible();
    } finally {
      held.resolve(
        refusal("attachment_upgrade_in_progress", { type: "https://x/problems/conflict" }),
      );
    }
    await expect.element(dialog.getByTestId("command-refusal")).toBeVisible();
    await submit.click();
    await vi.waitFor(() => expect(attempts).toBe(2));
  });

  test("explains when to retry Attach during a rolling update", async () => {
    answer = (path) =>
      path === "/api/v1/alert-groups"
        ? { status: 200, body: { items: [OTHER], next_cursor: null } }
        : refusal("attachment_upgrade_in_progress", { type: "https://x/problems/conflict" });
    await renderWith(<CommandButtons group={group("firing", ["attach"], { number: 1291 })} />);
    await page.getByRole("button", { name: "Attach to #…" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("radio", { name: /#1286 PostgresReplicaLag/ }).click();
    await dialog.getByRole("button", { name: "Attach", exact: true }).click();
    await expect
      .element(dialog.getByTestId("command-refusal"))
      .toHaveTextContent(
        "Muster is being upgraded. Try attaching again two minutes after the upgrade finishes.",
      );
    await i18n.changeLanguage("ru");
    await expect
      .element(dialog.getByTestId("command-refusal"))
      .toHaveTextContent(
        "Muster обновляется. Повторите присоединение через две минуты после завершения обновления.",
      );
  });

  test("a fast refusal removes the ineligible target even before a live hint", async () => {
    let searches = 0;
    answer = (path) => {
      if (path === "/api/v1/alert-groups") {
        searches += 1;
        return { status: 200, body: { items: searches === 1 ? [OTHER] : [], next_cursor: null } };
      }
      return path.endsWith("/attach") ? refusal("main_is_attached") : { status: 200, body: OTHER };
    };
    await renderWith(<CommandButtons group={group("firing", ["attach"], { number: 1291 })} />);
    await page.getByRole("button", { name: "Attach to #…" }).click();
    const dialog = page.getByRole("dialog");
    const radio = dialog.getByRole("radio", { name: /#1286 PostgresReplicaLag/ });
    await radio.click();
    const submit = dialog.getByRole("button", { name: "Attach", exact: true });
    await submit.click();
    await expect.element(dialog.getByTestId("command-refusal")).toBeVisible();
    await expect.element(radio).not.toBeInTheDocument();
    await expect.element(submit).toBeDisabled();
    expect(searches).toBe(2);
  });

  test("a refused Attach says why at the search field, and the dialog stays open", async () => {
    const g = group("firing", ["attach"], { number: 1291 });
    answer = (path) =>
      path === "/api/v1/alert-groups"
        ? { status: 200, body: { items: [OTHER], next_cursor: null } }
        : refusal("main_is_attached", {
            related_alert_group: { id: MAIN.id, number: 1287 },
          });
    await renderWith(<CommandButtons group={g} />);
    await page.getByRole("button", { name: "Attach to #…" }).click();
    const dialog = page.getByRole("dialog", { name: "Attach #1291 to the main Alert Group" });
    await dialog.getByRole("radio", { name: /#1286 PostgresReplicaLag/ }).click();
    await dialog.getByRole("button", { name: "Attach", exact: true }).click();
    await expect
      .element(dialog.getByTestId("command-refusal"))
      .toHaveTextContent(
        "That Alert Group is attached itself: attach to its main Alert Group #1287 instead.",
      );
    await expect
      .element(dialog.getByLabelText("Number or title"))
      .toHaveAccessibleDescription(
        "That Alert Group is attached itself: attach to its main Alert Group #1287 instead.",
      );
  });

  test("an attached Alert Group's page offers no button: its Detach sits in the notice, Add Note in the Note box", async () => {
    await renderWith(
      <div data-testid="page">
        <CommandButtons
          group={group("acknowledged", ["add_note", "detach"], {
            attached_to: { id: MAIN.id, number: 1287 },
          })}
        />
      </div>,
    );
    await expect.element(page.getByTestId("page")).toBeInTheDocument();
    expect(page.getByTestId("command-buttons").query()).toBeNull();
    expect(document.querySelectorAll("button")).toHaveLength(0);
  });

  test("the menu of an attached row offers Detach alone and sends it", async () => {
    const g = group("acknowledged", ["add_note", "detach"], {
      attached_to: { id: MAIN.id, number: 1287 },
    });
    answer = () => ({
      status: 200,
      body: {
        outcome: "done",
        alert_group: { ...g, attached_to: null, allowed_commands: ["unacknowledge", "attach"] },
      },
    });
    await renderWith(<CommandMenu group={g} />);
    await page.getByRole("button", { name: "Commands for #412" }).click();
    const items = page.getByRole("menuitem");
    await expect.element(items.first()).toBeVisible();
    expect(items.elements().map((e) => e.textContent)).toEqual(["Detach"]);
    await page.getByRole("menuitem", { name: "Detach" }).click();
    await vi.waitFor(() =>
      expect(posted()?.path).toBe("/api/v1/alert-groups/AG0000000000AA/detach"),
    );
  });

  test("speaks Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderWith(<CommandButtons group={group("firing", ["acknowledge", "attach"])} />);
    expect(await buttonTexts()).toEqual(["Подтвердить", "Присоединить к #…"]);
  });
});

describe("CommandMenu", () => {
  test("a list row offers the same Commands in its menu", async () => {
    const g = group("firing", ["acknowledge", "resolve", "snooze", "add_note"]);
    answer = () => ({ status: 200, body: { outcome: "done", alert_group: g } });
    await renderWith(<CommandMenu group={g} />);
    await page.getByRole("button", { name: "Commands for #412" }).click();
    const items = page.getByRole("menuitem");
    await expect.element(items.first()).toBeVisible();
    expect(items.elements().map((e) => e.textContent)).toEqual([
      "Acknowledge",
      "Resolve",
      "Snooze",
    ]);
    await page.getByRole("menuitem", { name: "Acknowledge" }).click();
    await vi.waitFor(() => expect(requests).toHaveLength(1));
    expect(requests[0]?.path).toBe("/api/v1/alert-groups/AG0000000000AA/acknowledge");
  });

  test("a refusal from the menu shows under it", async () => {
    answer = () => refusal("already_resolved");
    await renderWith(<CommandMenu group={group("firing", ["acknowledge"])} />);
    await page.getByRole("button", { name: "Commands for #412" }).click();
    await page.getByRole("menuitem", { name: "Acknowledge" }).click();
    await expect
      .element(page.getByTestId("command-refusal"))
      .toHaveTextContent("This Alert Group is already resolved.");
  });

  test("a Viewer's row has no menu", async () => {
    await renderWith(
      <div data-testid="row">
        <CommandMenu group={group("firing", [])} />
      </div>,
    );
    await expect.element(page.getByTestId("row")).toBeInTheDocument();
    expect(page.getByTestId("command-menu").query()).toBeNull();
  });
});

describe("bulkItemText", () => {
  test("names each Alert Group with its outcome", async () => {
    const t = i18n.t;
    expect(bulkItemText(t, { alert_group_id: "AG1", number: 7, outcome: "done" })).toBe("#7: done");
    expect(
      bulkItemText(
        t,
        { alert_group_id: "AG1", number: 7, outcome: "skipped", code: "owned_by_other" },
        "admin",
      ),
    ).toBe("#7: skipped: owned by admin");
    expect(
      bulkItemText(t, {
        alert_group_id: "AG1",
        number: 7,
        outcome: "refused",
        code: "already_resolved",
      }),
    ).toBe("#7: This Alert Group is already resolved.");
    expect(
      bulkItemText(t, {
        alert_group_id: "AGX",
        number: null,
        outcome: "failed",
        code: "not_found",
      }),
    ).toBe("AGX: not found");
    // An attached Alert Group refused by a bulk Acknowledge names its main Alert Group once it was read.
    const attached = {
      alert_group_id: "AG1",
      number: 1288,
      outcome: "refused" as const,
      code: "alert_group_attached",
    };
    expect(bulkItemText(t, attached, undefined, { id: "AG000000001287", number: 1287 })).toBe(
      "#1288: This Alert Group follows #1287; act on #1287, or detach it first.",
    );
    expect(
      bulkItemText(t, {
        alert_group_id: "AG2",
        number: 1289,
        outcome: "refused",
        code: "already_resolved",
      }),
    ).toBe("#1289: This Alert Group is already resolved.");
    await i18n.changeLanguage("ru");
    expect(bulkItemText(t, attached, undefined, { id: "AG000000001287", number: 1287 })).toBe(
      "#1288: Эта группа алертов следует за #1287; действуйте в #1287 или сначала отсоедините её.",
    );
    expect(
      bulkItemText(
        t,
        { alert_group_id: "AG1", number: 7, outcome: "skipped", code: "owned_by_other" },
        "admin",
      ),
    ).toBe("#7: пропущена: владелец admin");
  });
});
